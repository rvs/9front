package qemu

import "syscall"

// procattr has qemu die with the test that started it, even if the test
// binary is killed.
func procattr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
}
