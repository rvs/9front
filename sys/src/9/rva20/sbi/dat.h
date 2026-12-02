typedef struct Board Board;
typedef struct Hart Hart;
typedef struct Lock Lock;
typedef struct Ureg Ureg;

struct Lock
{
	ulong	key;
};

/* saved by mtrap */
struct Ureg
{
	uvlong	r[32];		/* r[0] is mepc */
	uvlong	cause;
	uvlong	tval;
};

struct Hart
{
	int	id;
	int	state;		/* HSM */
	uvlong	addr;		/* hart_start entry */
	uvlong	arg;		/* and its a1 */
	ulong	ipi;		/* post a supervisor software interrupt */
	uvlong	fence;		/* harts waiting for this one to fence */
	int	sstc;		/* stimecmp, not mtimecmp */
	Ureg	*ureg;
};

struct Board
{
	char	*name;
	int	boothart;
	uintptr	clint;
	uintptr	uart;		/* 8250 */
	int	uartshift;	/* log2 of its register spacing */
	void	(*reset)(int);	/* SRST type: 0 shutdown, 1 cold, 2 warm */
};

enum {				/* SBI errors */
	Ok		= 0,
	Efailed		= -1,
	Enotsupp	= -2,
	Einval		= -3,
	Eaddr		= -5,
	Eavail		= -6,
};

enum {				/* HSM hart states */
	Started,
	Stopped,
	Startpending,
	Stoppending,
};

extern Board	board;
extern Hart	hart[NHART];
