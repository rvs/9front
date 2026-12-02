/*
 * 9sbi layout.  The monitor is resident in the first MONSIZE bytes
 * of DRAM, below a kernel's CONFADDR, and fenced off by PMP; the
 * hart stacks are at its top, a Ureg at the top of each.  The kernel
 * is KERNOFF above the monitor, which puts the monitor at its VDRAM.
 */
#define MASK(w)		((1u<<(w))-1)
#define VMASK(w)	((1ull<<(w))-1)

#define MONSIZE		0x10000
#define KERNOFF		0x200000
#define NHART		8		/* harts served; others halt */
#define STACKSHIFT	11
#define STACKSIZE	(1<<STACKSHIFT)
#define FRAMESIZE	(34*8)		/* sizeof(Ureg) */
