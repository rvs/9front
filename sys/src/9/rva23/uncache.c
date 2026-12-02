/*
 * Uncached DMA memory: RAM set aside at boot and made non-cacheable
 * in place with Svpbmt while only this hart runs, so that no other
 * hart's TLB can hold the old entries.  A kernel directory for harts
 * without Svpbmt supplies its own uncache.c.
 */
#include "u.h"
#include "../port/lib.h"
#include "mem.h"
#include "dat.h"
#include "fns.h"

enum {
	Ucsize	= MiB,		/* for ucalloc, besides the soc's ucsize */
};

extern u64int *sv39;

static struct {
	Lock;
	uintptr	next;
	uintptr	top;
} ucram;

static uintptr fbbase, fblimit;	/* the firmware's framebuffer, if uncached */

/*
 * Make [va, va+size) non-cacheable in kmapram's RAM tables, splitting
 * 2MiB leaves into 4KiB ones; 0 if the range isn't mapped by them.
 */
static int
kmapnc(uintptr va, usize size)
{
	uintptr a, e, pa;
	u64int *pte, *l3;
	int j;

	if(va >= UZERO || size > UZERO - va)
		return 0;
	e = va + size;
	for(a = va & ~(PGLSZ(2)-1); a < e; a += PGLSZ(2))
		if((sv39[PTLX(a, 2)] & (PTEVALID|PTEREAD|PTEWRITE|PTEEXEC)) != PTEVALID)
			return 0;

	/* write back and drop what the cacheable mapping holds */
	coherence();
	for(a = va & ~(Cachelinesz-1); a < e; a += Cachelinesz)
		cboflush((void*)a);
	coherence();

	for(a = va & ~(BY2PG-1); a < e; a += BY2PG){
		pte = &((u64int*)PTE2PA(sv39[PTLX(a, 2)]))[PTLX(a, 1)];
		if(*pte & (PTEREAD|PTEWRITE|PTEEXEC)){
			l3 = mallocalign(BY2PG, BY2PG, 0, 0);
			if(l3 == nil)
				panic("kmapnc: no memory");
			pa = PTE2PA(*pte);
			for(j = 0; j < 512; j++)
				l3[j] = PA2PTE(pa + j*BY2PG) | (*pte & 0x3FF);
			coherence();
			*pte = PA2PTE((uintptr)l3) | PTEVALID;
		}
		pte = &((u64int*)PTE2PA(*pte))[PTLX(a, 0)];
		*pte = (*pte & ~PTEPBMT) | PTEUNCACHED;
	}
	coherence();
	flushalltlb();
	return 1;
}

/*
 * Before the other harts start: set aside Ucsize, and as much more
 * as the soc module asks for, for ucalloc, and make that and the
 * firmware's framebuffer non-cacheable.
 */
void
ucinit(void)
{
	Socmod *s;
	usize size;
	uvlong fb, fbsize;

	size = Ucsize;
	s = socfind();
	if(s != nil)
		size += s->ucsize;
	ucram.next = (uintptr)xspanalloc(size, BY2PG, 0);
	ucram.top = ucram.next + size;
	if(!kmapnc(ucram.next, size))
		panic("ucinit: %#p not in RAM", ucram.next);
	if(dtbframebuffer(&fb, &fbsize) == 0 && kmapnc(fb, fbsize)){
		fbbase = fb;
		fblimit = fb + fbsize;
	}
}

/*
 * Zeroed memory from what ucinit set aside, never to be freed;
 * align is a power of 2, and the block crosses no multiple of span.
 */
void*
ucallocalign(usize size, int align, usize span)
{
	uintptr a;

	ilock(&ucram);
	a = ROUND(ucram.next, align);
	if(span != 0 && a/span != (a+size-1)/span)
		a = ROUND(a, span);
	if(a > ucram.top || size > ucram.top - a){
		iunlock(&ucram);
		return nil;
	}
	ucram.next = a + size;
	iunlock(&ucram);
	return (void*)a;
}

void*
ucalloc(usize size)
{
	return ucallocalign(size, 32, 0);
}

void
ucfree(void*)
{
}

/*
 * v, if [v, v+size) lies in the firmware's framebuffer, made
 * non-cacheable by ucinit.  Changing the mapping of anything else now
 * would need a TLB shootdown; ucalloc has the only other uncached
 * memory.
 */
void*
mmuuncache(void *v, usize size)
{
	uintptr a;

	a = (uintptr)v;
	if(a >= fbbase && a < fblimit && size <= fblimit - a)
		return v;
	return nil;
}
