// Bvf-lab boots kernels built by GitHub Actions on a BeagleV-Fire and
// reports the results as check runs.
//
//	nix boot [-config file] [-raw file] kernel
//	nix boot -recover
//	nix serve [-config file]
//	nix plan [-config file]
//	nix agent [-config file]
//	nix remote [-config file]
//	nix 9p [-listen addr] [-v] dir
//	nix qemu [-386 | -amd64 | -arm64 | -riscv64] [flags]
//	nix qemutest [-o dir] [-j n] kernel [test ...]
//	nix etsoc1 -firmware fw_jump.bin [flags] kernel [check ...]
//	nix bench -list | -script | -show a.json | -compare a.json b.json
//
// serve and plan run on the controller, which holds the GitHub App's
// key; agent runs next to the board and remote is the forced command
// through which the controller reaches it.  With agent set in the
// configuration, boot and serve use the board through the agent.  9p
// serves the board's root; qemu and qemutest run the CI's launcher and
// kernel tests in QEMU, .github/ci/qemu and qemutest.sh, of the
// checkout they are in, and etsoc1 boots 9maxion on an ET-SoC-1 card's
// Maxion cores and tests it there.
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
	case "bench":
		err = runBench(os.Args[2:])
	case "etsoc1":
		err = runETSoC1(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "nix: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "usage: nix boot|serve|plan|agent|remote|9p|qemu|qemutest|etsoc1|bench [flags] ...\n")
	os.Exit(2)
}
