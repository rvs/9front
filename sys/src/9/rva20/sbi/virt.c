/*
 * QEMU virt machine
 */
#include <u.h>
#include "mem.h"
#include "dat.h"
#include "fns.h"

enum {
	Testdev		= 0x100000,	/* sifive,test0 */
	 Poweroff	= 0x5555,
	 Reboot		= 0x7777,
};

static void
reset(int type)
{
	*(ulong*)Testdev = type == 0 ? Poweroff : Reboot;
}

Board board = {
	"QEMU virt",
	0,		/* boothart */
	0x2000000,	/* clint */
	0x10000000,	/* uart */
	0,		/* uartshift */
	reset,
};
