package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"

	"bvflab/internal/ninep"
	"bvflab/internal/rootfs"
)

// serveRoot serves a directory over 9P, for the board to mount as its
// root: `nix 9p [-listen addr] [-v] dir`.  Under systemd socket
// activation the socket comes from systemd and -listen is ignored.
func serveRoot(args []string) error {
	fl := flag.NewFlagSet("9p", flag.ExitOnError)
	listen := fl.String("listen", "", "address to listen on, if not socket activated")
	verbose := fl.Bool("v", false, "log every 9P message")
	fl.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: nix 9p [-listen addr] [-v] dir\n")
		fl.PrintDefaults()
	}
	fl.Parse(args)
	if fl.NArg() != 1 {
		fl.Usage()
		os.Exit(2)
	}
	log := journal()

	l, err := activated()
	if err != nil {
		return err
	}
	if l == nil {
		if *listen == "" {
			return errors.New("9p: not socket activated and no -listen address")
		}
		if l, err = net.Listen("tcp", *listen); err != nil {
			return err
		}
	}
	fs := rootfs.New(fl.Arg(0))
	defer fs.Close()
	var opts []ninep.ServerOpt
	if *verbose {
		opts = append(opts, ninep.WithServerLogger(slogPrintf{log}))
	}
	srv := ninep.NewServer(fs, opts...)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Info("serving", "dir", fl.Arg(0), "addr", l.Addr().String())
	// ServeContext waits for open connections, and the board keeps
	// its connection until it powers off: close them all.
	ll := &loggedListener{Listener: l, log: log, conns: map[*loggedConn]bool{}}
	go func() {
		<-ctx.Done()
		ll.closeAll()
	}()
	return srv.ServeContext(ctx, ll)
}

// activated is the listening socket systemd passed, if it did; see
// sd_listen_fds(3).
func activated() (net.Listener, error) {
	if os.Getenv("LISTEN_PID") != strconv.Itoa(os.Getpid()) {
		return nil, nil
	}
	n, _ := strconv.Atoi(os.Getenv("LISTEN_FDS"))
	os.Unsetenv("LISTEN_PID")
	os.Unsetenv("LISTEN_FDS")
	os.Unsetenv("LISTEN_FDNAMES")
	if n != 1 {
		return nil, fmt.Errorf("9p: systemd passed %d sockets, want 1", n)
	}
	f := os.NewFile(3, "systemd socket")
	defer f.Close()
	return net.FileListener(f)
}

type slogPrintf struct{ log *slog.Logger }

func (s slogPrintf) Printf(format string, v ...any) { s.log.Info(fmt.Sprintf(format, v...)) }

// loggedListener logs connections as they come and go, and keeps them
// so that they can be closed.
type loggedListener struct {
	net.Listener
	log *slog.Logger

	mu     sync.Mutex
	conns  map[*loggedConn]bool
	closed bool
}

func (l *loggedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	l.log.Info("connected", "from", c.RemoteAddr().String())
	lc := &loggedConn{Conn: c, l: l}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		c.Close()
	} else {
		l.conns[lc] = true
	}
	return lc, nil
}

func (l *loggedListener) closeAll() {
	l.mu.Lock()
	l.closed = true
	conns := l.conns
	l.conns = nil
	l.mu.Unlock()
	for c := range conns {
		c.Close()
	}
}

type loggedConn struct {
	net.Conn
	l    *loggedListener
	once sync.Once
}

func (c *loggedConn) Close() error {
	c.once.Do(func() {
		c.l.log.Info("disconnected", "from", c.RemoteAddr().String())
		c.l.mu.Lock()
		delete(c.l.conns, c)
		c.l.mu.Unlock()
	})
	return c.Conn.Close()
}
