/*
 * 9sbi: a resident machine-mode monitor that serves the SBI calls
 * of Plan 9 kernels in place of OpenSBI.  The boot hart enters the
 * kernel that follows the monitor; the others park until HSM starts
 * them, and return to the monitor when they stop, ready for the
 * next kernel.
 */
#include <u.h>
#include "mem.h"
#include "../../rva23/riscv64.h"
#include "dat.h"
#include "fns.h"

enum {
	Base		= 0x10,		/* extension; those below are legacy */
};

enum {				/* menvcfg */
	Cbie		= 3<<4,
	Cbcfe		= 1<<6,
	Cbze		= 1<<7,
	Pbmte		= 1ULL<<62,
	Stce		= 1ULL<<63,
};

enum {
	Bootimagic	= 0x05435352,	/* "RSC\5" at 56 */
	Implid		= 57,		/* '9' */
	Implvers	= 1,
};

#define MSIP(id)	((ulong*)(board.clint + 4*(id)))
#define MTIMECMP(id)	((uvlong*)(board.clint + 0x4000 + 8*(id)))

Hart	hart[NHART];

static int	nready = 1;	/* data, not bss: cleared when bss is */
static uvlong	present;	/* harts that came up */
static uintptr	monbase;
static Lock	hsmlock;
static Lock	fencelock;

extern char	edata[], end[];

void
lock(Lock *l)
{
	while(tas(&l->key) != 0)
		pause();
}

void
unlock(Lock *l)
{
	coherence();
	l->key = 0;
}

static void
hartinit(Hart *h)
{
	h->ureg = (Ureg*)(monbase + MONSIZE - h->id*STACKSIZE - FRAMESIZE);
	*MTIMECMP(h->id) = ~0ULL;
	putmideleg(Ssie|Stie|Seie);
	putmedeleg(1<<Instaddralign | 1<<Instaccess | 1<<Illinst | 1<<Breakpt |
		1<<Loadaddralign | 1<<Loadaccess | 1<<Storeaddralign |
		1<<Storeaccess | 1<<Envcalluser | 1<<Instpage | 1<<Loadpage |
		1<<Storepage);
	putmcounteren(7);
	if(putmenvcfg(Cbie|Cbcfe|Cbze|Pbmte|Stce) == 0)
		h->sstc = (getmenvcfg() & Stce) != 0;
	/* no supervisor access to the monitor, all to the rest */
	putpmp(Pmpnapot | (Pmpnapot|Pmpr|Pmpw|Pmpx)<<8,
		(monbase | (MONSIZE/2-1)) >> 2, ~0ULL);
	setmie(Msie);
}

static void
ipiintr(Hart *h)
{
	uvlong f;

	*MSIP(h->id) = 0;
	coherence();
	if(h->ipi){
		h->ipi = 0;
		setmip(Ssie);
	}
	f = h->fence;
	if(f != 0){
		sfencevma();
		fencei();
		lock(&fencelock);
		h->fence &= ~f;
		unlock(&fencelock);
	}
}

/*
 * wait in the monitor until HSM starts the hart
 */
static void
park(Hart *h)
{
	int start;

	clrmie(Mtie);
	*MTIMECMP(h->id) = ~0ULL;
	if(h->sstc)
		putstimecmp(~0ULL);
	for(;;){
		ipiintr(h);
		lock(&hsmlock);
		start = h->state == Startpending;
		if(start)
			h->state = Started;
		unlock(&hsmlock);
		if(start)
			break;
		wfi();
	}
	clrmip(Ssie|Stie);
	h->ipi = 0;
	putmscratch(h->ureg);
	enters(h->addr, h->id, h->arg);
}

static int
targets(uvlong *mp, uvlong mask, uvlong base)
{
	if(base == ~0ULL){
		*mp = present;
		return Ok;
	}
	if(base >= NHART || (mask<<base)>>base != mask)
		return Einval;
	mask <<= base;
	if((mask & ~present) != 0)
		return Einval;
	*mp = mask;
	return Ok;
}

static void
settimer(Hart *h, uvlong t)
{
	if(h->sstc){
		putstimecmp(t);
		return;
	}
	*MTIMECMP(h->id) = t;
	clrmip(Stie);
	setmie(Mtie);
}

static int
sendipi(Hart *h, uvlong mask, uvlong base)
{
	int i;

	if(targets(&mask, mask, base) != Ok)
		return Einval;
	for(i = 0; i < NHART; i++){
		if((mask & 1ULL<<i) == 0)
			continue;
		if(i == h->id){
			setmip(Ssie);
			continue;
		}
		hart[i].ipi = 1;
		coherence();
		*MSIP(i) = 1;
	}
	return Ok;
}

/*
 * Every remote fence is a full sfence.vma and fence.i.  The
 * targets fence in their machine software interrupt and clear
 * our bit; while waiting we serve requests to us, so two harts
 * fencing each other do not deadlock.
 */
static int
rfence(Hart *h, uvlong mask, uvlong base)
{
	int i;
	uvlong bit;

	if(targets(&mask, mask, base) != Ok)
		return Einval;
	bit = 1ULL<<h->id;
	if(mask & bit){
		sfencevma();
		fencei();
		mask &= ~bit;
	}
	if(mask == 0)
		return Ok;
	lock(&fencelock);
	for(i = 0; i < NHART; i++)
		if(mask & 1ULL<<i)
			hart[i].fence |= bit;
	unlock(&fencelock);
	for(i = 0; i < NHART; i++)
		if(mask & 1ULL<<i)
			*MSIP(i) = 1;
	for(i = 0; i < NHART; i++)
		while((mask & 1ULL<<i) != 0 && (hart[i].fence & bit) != 0){
			ipiintr(h);
			pause();
		}
	return Ok;
}

static int
hsmstart(uvlong id, uvlong addr, uvlong arg)
{
	Hart *t;
	int r;

	if(id >= NHART || (present & 1ULL<<id) == 0)
		return Einval;
	if(addr >= monbase && addr < monbase+MONSIZE)
		return Eaddr;
	t = &hart[id];
	r = Eavail;
	lock(&hsmlock);
	if(t->state == Stopped){
		t->addr = addr;
		t->arg = arg;
		t->state = Startpending;
		r = Ok;
	}
	unlock(&hsmlock);
	if(r == Ok)
		*MSIP(id) = 1;
	return r;
}

static int
probe(uvlong ext)
{
	switch(ext){
	case 0: case 1: case 2: case 3: case 8:
	case Base: case SBITIME: case SBISPI: case SBIRFNC: case HSM: case SRST:
		return 1;
	}
	return 0;
}

static void
ecall(Hart *h, Ureg *u)
{
	uvlong *a;
	vlong err, val;

	a = &u->r[10];
	if(a[7] < Base){
		switch(a[7]){
		case 0:
			settimer(h, a[0]);
			a[0] = 0;
			break;
		case 1:
			uartputc(a[0]);
			a[0] = 0;
			break;
		case 2:
			a[0] = uartgetc();
			break;
		case 3:
			clrmip(Ssie);
			a[0] = 0;
			break;
		case 8:
			board.reset(0);
			/* fall through */
		default:
			a[0] = Enotsupp;
		}
		return;
	}
	err = Ok;
	val = 0;
	switch(a[7]){
	case Base:
		switch(a[6]){
		case 0:
			val = 3;		/* v0.3 */
			break;
		case 1:
			val = Implid;
			break;
		case 2:
			val = Implvers;
			break;
		case 3:
			val = probe(a[0]);
			break;
		case 4:
			val = mvendorid();
			break;
		case 5:
			val = marchid();
			break;
		case 6:
			val = mimpid();
			break;
		default:
			err = Enotsupp;
		}
		break;
	case SBITIME:
		if(a[6] == 0)
			settimer(h, a[0]);
		else
			err = Enotsupp;
		break;
	case SBISPI:
		if(a[6] == 0)
			err = sendipi(h, a[0], a[1]);
		else
			err = Enotsupp;
		break;
	case SBIRFNC:
		if(a[6] <= 2)
			err = rfence(h, a[0], a[1]);
		else
			err = Enotsupp;
		break;
	case HSM:
		switch(a[6]){
		case 0:
			err = hsmstart(a[0], a[1], a[2]);
			break;
		case 1:
			lock(&hsmlock);
			h->state = Stopped;
			unlock(&hsmlock);
			park(h);
			break;
		case 2:
			if(a[0] >= NHART || (present & 1ULL<<a[0]) == 0)
				err = Einval;
			else
				val = hart[a[0]].state;
			break;
		default:
			err = Enotsupp;
		}
		break;
	case SRST:
		if(a[6] != 0)
			err = Enotsupp;
		else if(a[0] > 2)
			err = Einval;
		else{
			board.reset(a[0]);
			err = Enotsupp;
		}
		break;
	default:
		err = Enotsupp;
	}
	a[0] = err;
	a[1] = val;
}

void
trap(Ureg *u)
{
	Hart *h;

	h = &hart[mhartid()];
	switch(u->cause){
	case Rv64intr|Mchtmrintr:
		clrmie(Mtie);
		setmip(Stie);
		break;
	case Rv64intr|Mchswintr:
		ipiintr(h);
		break;
	case Envcallsup:
		u->r[0] += 4;
		ecall(h, u);
		break;
	default:
		panic("trap %#llux pc %#llux tval %#llux",
			u->cause, u->r[0], u->tval);
	}
}

void
mfault(uvlong cause, uvlong pc, uvlong tval)
{
	panic("machine mode trap %#llux pc %#llux tval %#llux",
		cause, pc, tval);
}

void
cstart(uvlong id, uvlong dtb)
{
	Hart *h;
	char *p;
	uintptr kernel;

	h = &hart[id];
	if(id != board.boothart){
		while(nready)
			pause();
		h->id = id;
		hartinit(h);
		lock(&hsmlock);
		h->state = Stopped;
		present |= 1ULL<<id;
		unlock(&hsmlock);
		park(h);
	}
	for(p = edata; p < end; p++)
		*p = 0;
	monbase = (uintptr)_start;
	h->id = id;
	h->state = Started;
	hartinit(h);
	present |= 1ULL<<id;
	coherence();
	nready = 0;
	print("\n9sbi: %s, hart %d\n", board.name, (int)id);
	if(monbase & (MONSIZE-1))
		panic("monitor at %#p, not %#ux-aligned", monbase, MONSIZE);
	if((uintptr)end > monbase + MONSIZE - NHART*STACKSIZE)
		panic("monitor too big: end %#p", end);
	kernel = monbase + KERNOFF;
	if(*(ulong*)(kernel+56) != Bootimagic)
		panic("no kernel at %#p", kernel);
	putmscratch(h->ureg);
	enters(kernel, id, dtb);
}
