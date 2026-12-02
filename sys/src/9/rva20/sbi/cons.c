/*
 * 8250 console and a minimal print
 */
#include <u.h>
#include "mem.h"
#include "dat.h"
#include "fns.h"

enum {
	Thr	= 0,
	Rbr	= 0,
	Lsr	= 5,
	 Dr	= 0x01,
	 Thre	= 0x20,
};

static Lock	printlock;

static ulong
uartrd(int r)
{
	if(board.uartshift == 2)
		return *(ulong*)(board.uart + 4*r);
	return *(uchar*)(board.uart + (r<<board.uartshift));
}

static void
uartwr(int r, ulong v)
{
	if(board.uartshift == 2)
		*(ulong*)(board.uart + 4*r) = v;
	else
		*(uchar*)(board.uart + (r<<board.uartshift)) = v;
}

void
uartputc(int c)
{
	if(c == '\n')
		uartputc('\r');
	while((uartrd(Lsr) & Thre) == 0)
		pause();
	uartwr(Thr, c);
}

int
uartgetc(void)
{
	if((uartrd(Lsr) & Dr) == 0)
		return -1;
	return uartrd(Rbr) & 0xff;
}

static void
puts(char *s)
{
	while(*s != 0)
		uartputc(*s++);
}

static void
putnum(uvlong v, int base, int sharp, int neg)
{
	char buf[24], *p;

	p = buf + sizeof buf;
	*--p = 0;
	do {
		*--p = "0123456789abcdef"[v % base];
		v /= base;
	} while(v != 0);
	if(sharp && base == 16){
		*--p = 'x';
		*--p = '0';
	}
	if(neg)
		*--p = '-';
	puts(p);
}

/* %d %x %p %s %c, with flags # l ll u */
static void
vprint(char *fmt, va_list arg)
{
	int c, l, sharp, isunsigned;
	vlong v;

	while((c = *fmt++) != 0){
		if(c != '%'){
			uartputc(c);
			continue;
		}
		l = sharp = isunsigned = 0;
		for(;;){
			c = *fmt++;
			if(c == '#')
				sharp = 1;
			else if(c == 'l')
				l++;
			else if(c == 'u')
				isunsigned = 1;
			else
				break;
		}
		switch(c){
		case 0:
			return;
		case 'd':
		case 'x':
			if(l >= 2)
				v = va_arg(arg, vlong);
			else if(isunsigned || c == 'x')
				v = va_arg(arg, ulong);
			else
				v = va_arg(arg, long);
			if(c == 'x')
				putnum(v, 16, sharp, 0);
			else if(v < 0 && !isunsigned)
				putnum(-v, 10, 0, 1);
			else
				putnum(v, 10, 0, 0);
			break;
		case 'p':
			putnum(va_arg(arg, uintptr), 16, sharp, 0);
			break;
		case 's':
			puts(va_arg(arg, char*));
			break;
		case 'c':
			uartputc(va_arg(arg, int));
			break;
		default:
			uartputc('%');
			uartputc(c);
		}
	}
}

void
print(char *fmt, ...)
{
	va_list arg;

	lock(&printlock);
	va_start(arg, fmt);
	vprint(fmt, arg);
	va_end(arg);
	unlock(&printlock);
}

void
panic(char *fmt, ...)
{
	va_list arg;

	lock(&printlock);
	puts("9sbi: panic: ");
	va_start(arg, fmt);
	vprint(fmt, arg);
	va_end(arg);
	puts("\n");
	unlock(&printlock);
	for(;;)
		wfi();
}
