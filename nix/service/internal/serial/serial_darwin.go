package serial

import (
	"syscall"
	"unsafe"
)

// The speeds are the rates themselves.
var bauds = map[int]uint64{
	9600:   9600,
	19200:  19200,
	38400:  38400,
	57600:  57600,
	115200: 115200,
	230400: 230400,
	460800: 460800,
	921600: 921600,
}

var fread = int32(1) // FREAD of sys/fcntl.h: the input queue

const (
	tcgets  = syscall.TIOCGETA
	tcsets  = syscall.TIOCSETA
	crtscts = 0x30000 // CCTS_OFLOW | CRTS_IFLOW
	cbaud   = 0       // the speed is a field of its own
	tcflsh  = syscall.TIOCFLUSH
)

// TIOCFLUSH takes a pointer to the queues.
var flushArg = uintptr(unsafe.Pointer(&fread))
