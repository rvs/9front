// Copyright 2018 The gVisor Authors.
// Licensed under the Apache License, Version 2.0; see LICENSE.
//
// bvf-lab: replaces upstream's internal.Stat_t (golang.org/x/sys/unix)
// with the standard library's.

package ninep

import (
	"os"
	"syscall"
)

// statT is a file's native stat.
type statT = syscall.Stat_t

// infoToStat returns the native stat of fi, from os.Stat or os.Lstat.
func infoToStat(fi os.FileInfo) *statT {
	return fi.Sys().(*syscall.Stat_t)
}
