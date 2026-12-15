// Package serial reads the board's UART.  Open opens it read-only: the
// lab only ever listens to the board, never types at it.  OpenConsole
// opens a console to type at too, such as the Maxion's, or the board's
// for a person at a terminal, which Raw readies.
package serial

import (
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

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

type Port struct {
	f    *os.File
	excl bool
}

// Open opens path read-only in raw 8N1 mode at baud.
func Open(path string, baud int) (*Port, error) {
	return open(path, baud, syscall.O_RDONLY)
}

// OpenConsole opens path for reading and writing, in raw 8N1 mode at
// baud, and in exclusive mode: no one else can open it until it is
// closed.
func OpenConsole(path string, baud int) (*Port, error) {
	p, err := open(path, baud, syscall.O_RDWR)
	if err != nil {
		return nil, err
	}
	if err := p.control(tiocexcl, 0); err != nil {
		p.Close()
		return nil, fmt.Errorf("serial: %s: exclusive mode: %w", path, err)
	}
	p.excl = true
	return p, nil
}

func open(path string, baud int, mode int) (*Port, error) {
	speed, ok := bauds[baud]
	if !ok {
		return nil, fmt.Errorf("serial: unsupported baud rate %d", baud)
	}
	fd, err := syscall.Open(path, mode|syscall.O_NOCTTY|syscall.O_NONBLOCK|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("serial: %s: %w", path, err)
	}
	var t syscall.Termios
	if err := ioctl(fd, syscall.TCGETS, unsafe.Pointer(&t)); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("serial: %s is not a tty: %w", path, err)
	}
	// cfmakeraw, then 8N1 at speed, ignoring modem control lines.
	t.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON | syscall.IXOFF
	t.Oflag &^= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag &^= syscall.CSIZE | syscall.PARENB | syscall.CSTOPB | crtscts | cbaud
	t.Cflag |= syscall.CS8 | syscall.CREAD | syscall.CLOCAL | speed
	t.Ispeed, t.Ospeed = speed, speed
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 1, 0
	if err := ioctl(fd, syscall.TCSETS, unsafe.Pointer(&t)); err != nil {
		syscall.Close(fd)
		return nil, fmt.Errorf("serial: %s: set attributes: %w", path, err)
	}
	// The fd is non-blocking, so the os.File uses the runtime poller
	// and read deadlines work.
	return &Port{f: os.NewFile(uintptr(fd), path)}, nil
}

// ReadTimeout reads what is available, waiting at most d.
func (p *Port) ReadTimeout(b []byte, d time.Duration) (int, error) {
	if err := p.f.SetReadDeadline(time.Now().Add(d)); err != nil {
		return 0, err
	}
	return p.f.Read(b)
}

// Read reads, waiting as long as it takes; Close ends the wait.
func (p *Port) Read(b []byte) (int, error) {
	if err := p.f.SetReadDeadline(time.Time{}); err != nil {
		return 0, err
	}
	return p.f.Read(b)
}

// Write writes b, for a port opened with OpenConsole.
func (p *Port) Write(b []byte) (int, error) { return p.f.Write(b) }

// Discard drops input received but not yet read.
func (p *Port) Discard() error { return p.control(tcflsh, syscall.TCIFLUSH) }

func (p *Port) control(req, arg uintptr) error {
	rc, err := p.f.SyscallConn()
	if err != nil {
		return err
	}
	var ierr error
	err = rc.Control(func(fd uintptr) {
		_, _, e := syscall.Syscall(syscall.SYS_IOCTL, fd, req, arg)
		if e != 0 {
			ierr = e
		}
	})
	if err != nil {
		return err
	}
	return ierr
}

// Close closes the port, leaving exclusive mode first: a pty's master
// would keep it.
func (p *Port) Close() error {
	if p.excl {
		p.control(tiocnxcl, 0)
	}
	return p.f.Close()
}

// Raw puts the terminal f in raw mode, as QEMU's -serial stdio does:
// what is typed comes a byte at a time, unechoed, ^C and ^Z included,
// and what is written still gets its carriage returns.  restore puts
// the terminal back.
func Raw(f *os.File) (restore func(), err error) {
	fd := int(f.Fd())
	var old syscall.Termios
	if err := ioctl(fd, syscall.TCGETS, unsafe.Pointer(&old)); err != nil {
		return nil, fmt.Errorf("serial: %s is not a terminal: %w", f.Name(), err)
	}
	t := old
	t.Iflag &^= syscall.IGNBRK | syscall.BRKINT | syscall.PARMRK | syscall.ISTRIP |
		syscall.INLCR | syscall.IGNCR | syscall.ICRNL | syscall.IXON
	t.Oflag |= syscall.OPOST
	t.Lflag &^= syscall.ECHO | syscall.ECHONL | syscall.ICANON | syscall.ISIG | syscall.IEXTEN
	t.Cflag &^= syscall.CSIZE | syscall.PARENB
	t.Cflag |= syscall.CS8
	t.Cc[syscall.VMIN], t.Cc[syscall.VTIME] = 1, 0
	if err := ioctl(fd, syscall.TCSETS, unsafe.Pointer(&t)); err != nil {
		return nil, fmt.Errorf("serial: %s: set attributes: %w", f.Name(), err)
	}
	return func() { ioctl(fd, syscall.TCSETS, unsafe.Pointer(&old)) }, nil
}

func ioctl(fd int, req uint, arg unsafe.Pointer) error {
	if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, uintptr(fd), uintptr(req), uintptr(arg)); e != 0 {
		return e
	}
	return nil
}

// Linux constants absent from package syscall (asm-generic termbits.h
// and ioctls.h).
const (
	crtscts  = 0x80000000
	cbaud    = 0x100f
	tcflsh   = 0x540b
	tiocexcl = 0x540c
	tiocnxcl = 0x540d
)
