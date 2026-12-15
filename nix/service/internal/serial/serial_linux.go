package serial

import "syscall"

var bauds = map[int]uint32{
	9600:   syscall.B9600,
	19200:  syscall.B19200,
	38400:  syscall.B38400,
	57600:  syscall.B57600,
	115200: syscall.B115200,
	230400: syscall.B230400,
	460800: syscall.B460800,
	921600: syscall.B921600,
}

// Constants absent from package syscall (asm-generic termbits.h and
// ioctls.h).
const (
	tcgets   = syscall.TCGETS
	tcsets   = syscall.TCSETS
	crtscts  = 0x80000000
	cbaud    = 0x100f
	tcflsh   = 0x540b
	flushArg = syscall.TCIFLUSH // TCFLSH takes the queue as its argument
)
