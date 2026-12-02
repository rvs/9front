/* l.s */
void	_start(void);
void	clrmie(uvlong);
void	clrmip(uvlong);
void	coherence(void);
void	enters(uvlong, uvlong, uvlong);
void	fencei(void);
uvlong	getmenvcfg(void);
uvlong	marchid(void);
uvlong	mhartid(void);
uvlong	mimpid(void);
uvlong	mvendorid(void);
void	pause(void);
void	putmcounteren(uvlong);
void	putmedeleg(uvlong);
int	putmenvcfg(uvlong);
void	putmideleg(uvlong);
void	putmscratch(Ureg*);
int	putpmp(uvlong, uvlong, uvlong);
void	putstimecmp(uvlong);
void	setmie(uvlong);
void	setmip(uvlong);
void	sfencevma(void);
int	tas(ulong*);
void	wfi(void);

/* cons.c */
void	panic(char*, ...);
void	print(char*, ...);
int	uartgetc(void);
void	uartputc(int);

/* sbi.c */
void	cstart(uvlong, uvlong);
void	lock(Lock*);
void	mfault(uvlong, uvlong, uvlong);
void	trap(Ureg*);
void	unlock(Lock*);
