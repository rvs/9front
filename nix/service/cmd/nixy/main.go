// Nixy builds kernels and boots them on the machines of a lab: kernels
// that GitHub Actions builds, on the BeagleV-Fire, with the results
// reported as check runs, and local kernels on any target.
//
//	nixy boot [-config file] [-target name] [-raw file] kernel
//	nixy boot [-config file] [-target name] -recover
//	nixy boot [-config file] -list
//	nixy serve [-config file]
//	nixy plan [-config file]
//	nixy agent [-config file]
//	nixy remote [-config file]
//	nixy config [-config file] [-target name] [key]
//	nixy 9p [-listen addr] [-v] dir
//	nixy build [-C dir] [-idle d] arch amd64.tar.gz
//
// boot boots a kernel on a target and prints its console and the
// verdict.  The targets are those of the configuration, each of a style
// of boot, such as uboot, agent, qemu or etsoc1, and -list shows them
// (see package target); its "target" is the default.  The
// configuration is ~/.config/nixy/labs.json if there is one, else
// /etc/nixy/labs.json.
//
// serve and plan run on the controller, which holds the GitHub App's
// key; agent runs next to the board and remote is the forced command
// through which the controller reaches it.  Both serve and agent use
// the configuration's target: an agent target, for the controller, and
// the agent's uboot board.  9p serves the board's root.  config prints
// the path of the configuration, or a key of it or of a target, for
// the setup scripts.
//
// build rebuilds an architecture's userland and kernels in an amd64
// QEMU guest booted on a checkout, and packs them as arch.tar.gz, the
// tarball that kernel.yml uploads.
//
// The module's other program, in cmd, is bench, which compares the
// results of the benchmarks that nixy boot -bench runs.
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
		err = runBoot(os.Args[2:])
	case "serve":
		err = serve(os.Args[2:])
	case "plan":
		err = plan(os.Args[2:])
	case "agent":
		err = runAgent(os.Args[2:])
	case "remote":
		err = remote(os.Args[2:])
	case "config":
		err = runConfig(os.Args[2:])
	case "9p":
		err = serveRoot(os.Args[2:])
	case "build":
		err = runBuild(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixy: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintf(os.Stderr, "usage: nixy boot|serve|plan|agent|remote|config|9p|build [flags] ...\n")
	os.Exit(2)
}
