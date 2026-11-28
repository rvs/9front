# Maxion: things to know

The ET-SoC-1 Maxion kernel is ../rva23, with ../rva20's timer, cache
and DMA files, plus the files here.

## More than one hart

- The kernel never uses LR (erratum RTLMAX-635); cas.c provides
  cmpswap.  User code still can: in libc, agetl, acasl, agetv,
  acasv, agetp, acasp, cas, casp, casv and loadlinked use LR, so
  programs calling them should not run with more than one hart.  In
  the boot file system aux/kbdfs, mntgen and auth/factotum contain
  such code, but nothing in them calls it directly.
- With conf.nmach > 1, rva23 sets conf.copymode (as arm64 does): a
  forked child copies a page the first time it reads it, not when it
  writes it.

## Memory

- pexit posts the wait message before it frees the process's
  segments, so a large process's memory can still be in use after
  its parent's wait returns.  A large allocation straight after can
  then run the pager out, and with no swap it kills processes
  ("Killed: Insufficient physical memory").  Wait a few seconds.

## The packet mailbox

- The host polls the page across PCIe with uncached reads, so the
  link's speed shows in the throughput: TCP runs at about 7 Mbit/s
  with the card's link at 16 GT/s and at 3.7 to 4 at 2.5 GT/s.
  lspci -vv on the host shows the speed in LnkSta.  A root port
  whose LnkCtl2 target speed is 2.5 GT/s holds the link there until
  the target is raised and the link retrained.
