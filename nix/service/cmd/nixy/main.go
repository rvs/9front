// Bvf-lab boots kernels built by GitHub Actions on a BeagleV-Fire and
// reports the results as check runs.
//
//	nixy boot [-config file] [-raw file] kernel
//	nixy boot -recover
//	nixy serve [-config file]
//	nixy plan [-config file]
//	nixy agent [-config file]
//	nixy remote [-config file]
//	nixy 9p [-listen addr] [-v] dir
//	nixy qemu [-386 | -amd64 | -arm64 | -riscv64] [flags]
//	nixy qemutest [-o dir] [-j n] kernel [test ...]
//
// serve and plan run on the controller, which holds the GitHub App's
// key; agent runs next to the board and remote is the forced command
// through which the controller reaches it.  With agent set in the
// configuration, boot and serve use the board through the agent.  9p
// serves the board's root; qemu and qemutest run the CI's launcher and
// kernel tests in QEMU, .github/ci/qemu and qemutest.sh, of the
// checkout they are in.
//
// The module's other programs, in cmd, are etsoc1, which boots
// 9maxion on an ET-SoC-1 card's Maxion cores and tests it there, and
// bench, which compares the results of the benchmarks that etsoc1
// -bench and nixy boot -bench run.
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "boot":
		err = boot(os.Args[2:])
	case "serve":
		err = serve(os.Args[2:])
	case "plan":
		err = plan(os.Args[2:])
	case "agent":
		err = runAgent(os.Args[2:])
	case "remote":
		err = remote(os.Args[2:])
	case "9p":
		err = serveRoot(os.Args[2:])
	case "qemu":
		err = runQemu(os.Args[2:])
	case "qemutest":
		err = runQemuTest(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixy: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "usage: nixy boot|serve|plan|agent|remote|9p|qemu|qemutest [flags] ...\n")
	os.Exit(2)
}
