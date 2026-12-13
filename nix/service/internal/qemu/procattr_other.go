//go:build !linux

package qemu

import "syscall"

func procattr() *syscall.SysProcAttr { return nil }
