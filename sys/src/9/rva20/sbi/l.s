/*
 * 9sbi entry, trap vector and CSR access, all in machine mode.
 * mscratch holds this hart's Ureg while a supervisor runs and is
 * zero while the monitor does, so mtrap can tell the two apart.
 */
#include "mem.h"
#include "../../rva23/riscv64l.h"

#undef WFI
#define WFI	WORD	$0x10500073
#define SFENCE	WORD	$0x12000073
#define STIMECMP	0x14d

/*
 * every hart starts here, a0 its hartid, a1 the DTB
 */
TEXT	_start(SB), 1, $-4
	MOV	R0, CSR(MIE)
	MOV	R0, CSR(MSCRATCH)
	MOV	$mtrap(SB), R9
	MOV	R9, CSR(MTVEC)
	MOV	$setSB(SB), R3
	MOV	CSR(MHARTID), R10
	MOV	$NHART, R9
	BGEU	R9, R10, _halt
	/* stack below the hart's Ureg at the top of its slot */
	MOV	$_start(SB), R2
	MOV	$(MONSIZE-FRAMESIZE-8*XLEN), R9
	ADD	R9, R2
	SLL	$STACKSHIFT, R10, R9
	SUB	R9, R2
	JAL	R1, _reloc(SB)		/* leaves R10, R11 */
	MOV	R10, R8
	MOV	R11, (2*XLEN)(R2)
	JAL	R1, cstart(SB)
_halt:
	WFI
	JMP	_halt

/*
 * Traps from supervisor or user mode save all registers in the
 * Ureg at mscratch and run trap(Ureg*) on the stack below it.
 * Traps from machine mode can only be CSR probes: they skip the
 * instruction and leave -1 in R9.
 */
TEXT	mtrap(SB), 1, $-4
	CSRRW	CSR(MSCRATCH), R2, R2
	BEQ	R2, _mmode
	S(1); S(3); S(4); S(5); S(6); S(7); S(8); S(9)
	S(10); S(11); S(12); S(13); S(14); S(15); S(16); S(17)
	S(18); S(19); S(20); S(21); S(22); S(23); S(24); S(25)
	S(26); S(27); S(28); S(29); S(30); S(31)
	MOV	CSR(MSCRATCH), R9
	MOV	R9, (2*XLEN)(R2)
	MOV	CSR(MEPC), R9
	MOV	R9, 0(R2)
	MOV	CSR(MCAUSE), R9
	MOV	R9, (32*XLEN)(R2)
	MOV	CSR(MTVAL), R9
	MOV	R9, (33*XLEN)(R2)
	MOV	R0, CSR(MSCRATCH)
	MOV	$setSB(SB), R3
	MOV	R2, R8
	SUB	$(8*XLEN), R2
	JAL	R1, trap(SB)
	ADD	$(8*XLEN), R2
	MOV	0(R2), R9
	MOV	R9, CSR(MEPC)
	MOV	R2, CSR(MSCRATCH)
	P(1); P(3); P(4); P(5); P(6); P(7); P(8); P(9)
	P(10); P(11); P(12); P(13); P(14); P(15); P(16); P(17)
	P(18); P(19); P(20); P(21); P(22); P(23); P(24); P(25)
	P(26); P(27); P(28); P(29); P(30); P(31)
	P(2)
	MRET
_mmode:
	CSRRW	CSR(MSCRATCH), R2, R2
	MOV	CSR(MCAUSE), R9
	ADD	$-Illinst, R9
	BNE	R9, _mfault
	MOV	CSR(MEPC), R9
	ADD	$4, R9
	MOV	R9, CSR(MEPC)
	MOV	$-1, R9
	MRET
_mfault:
	MOV	$setSB(SB), R3
	MOV	CSR(MCAUSE), R8
	SUB	$(4*XLEN), R2
	MOV	CSR(MEPC), R9
	MOV	R9, (2*XLEN)(R2)
	MOV	CSR(MTVAL), R9
	MOV	R9, (3*XLEN)(R2)
	JAL	R1, mfault(SB)
	JMP	_halt

/* enters(pc, a0, a1): run pc in supervisor mode, paging off */
TEXT	enters(SB), 1, $-4
	MOV	R8, CSR(MEPC)
	MOV	$(Mpp|Mpie|Mprv|Fsst|Sie|Spie|Spp|Sum|Mxr|Tvm|Tw|Tsr), R9
	CSRRC	CSR(MSTATUS), R9, R0
	MOV	$(Mppsuper|Initial<<Fsshft), R9
	CSRRS	CSR(MSTATUS), R9, R0
	MOV	R0, CSR(SIE)
	MOV	R0, CSR(SATP)
	SFENCE
	FENCE_I
	MOV	a0+XLEN(FP), R10
	MOV	a1+(2*XLEN)(FP), R11
	MRET

TEXT	mhartid(SB), 1, $-4
	MOV	CSR(MHARTID), R8
	RET

TEXT	mvendorid(SB), 1, $-4
	MOV	CSR(MVENDORID), R8
	RET

TEXT	marchid(SB), 1, $-4
	MOV	CSR(MARCHID), R8
	RET

TEXT	mimpid(SB), 1, $-4
	MOV	CSR(MIMPLID), R8
	RET

TEXT	putmscratch(SB), 1, $-4
	MOV	R8, CSR(MSCRATCH)
	RET

TEXT	putmedeleg(SB), 1, $-4
	MOV	R8, CSR(MEDELEG)
	RET

TEXT	putmideleg(SB), 1, $-4
	MOV	R8, CSR(MIDELEG)
	RET

TEXT	putmcounteren(SB), 1, $-4
	MOV	R8, CSR(MCOUNTEREN)
	RET

TEXT	setmie(SB), 1, $-4
	CSRRS	CSR(MIE), R8, R0
	RET

TEXT	clrmie(SB), 1, $-4
	CSRRC	CSR(MIE), R8, R0
	RET

TEXT	setmip(SB), 1, $-4
	CSRRS	CSR(MIP), R8, R0
	RET

TEXT	clrmip(SB), 1, $-4
	CSRRC	CSR(MIP), R8, R0
	RET

TEXT	putstimecmp(SB), 1, $-4
	MOV	R8, CSR(STIMECMP)
	RET

/* the probes return -1 if the CSR is missing, getmenvcfg 0 */
TEXT	getmenvcfg(SB), 1, $-4
	MOV	$0, R8
	MOV	CSR(MENVCFG), R8
	RET

TEXT	putmenvcfg(SB), 1, $-4
	MOV	$0, R9
	MOV	R8, CSR(MENVCFG)
	MOV	R9, R8
	RET

/* putpmp(cfg, addr0, addr1) sets the first two entries */
TEXT	putpmp(SB), 1, $-4
	MOV	$0, R9
	MOV	addr0+XLEN(FP), R10
	MOV	R10, CSR(PMPADDR)
	BNE	R9, _pmpout
	MOV	addr1+(2*XLEN)(FP), R10
	MOV	R10, CSR(PMPADDR+1)
	MOV	R8, CSR(PMPCFG)
	SFENCE
_pmpout:
	MOV	R9, R8
	RET

TEXT	sfencevma(SB), 1, $-4
	SFENCE
	RET

TEXT	fencei(SB), 1, $-4
	FENCE_I
	RET

TEXT	coherence(SB), 1, $-4
	FENCE
	RET

TEXT	pause(SB), 1, $-4
	PAUSE
	RET

TEXT	wfi(SB), 1, $-4
	WFI
	RET

TEXT	tas(SB), 1, $-4
	MOV	$1, R9
	AMOW(Amoswap, AQ|RL, 9, ARG, ARG)
	RET
