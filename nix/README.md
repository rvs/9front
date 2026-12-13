# nixy

This is the former bvf-lab tool. Its executable is named `nixy`, not
`nix`, which is the Nix package manager's: the two are unrelated. The
existing bvf-lab service, account, configuration paths, and retest
command retain their names for compatibility. Check the destination
before installing: the setup scripts use `/usr/local/bin/nixy`. The
controller installer refuses to overwrite a different file there,
including an older version of this program; inspect and replace it
deliberately when upgrading. Before the rename the program was
installed as `/usr/local/bin/nix`: the installers leave that file,
which may be another program's, and the units no longer run it; remove
it by hand once they run `nixy`.

Boots the riscv64 kernels that the `kernel.yml` workflow of a GitHub
repository builds on a BeagleV-Fire, and reports each as a check run on
the commit.

The lab is split in two so that the GitHub App's key stays off the
machine next to the board:

- The **controller** (`nixy serve`, on a trusted machine) holds the
  App's key and does all the GitHub work: it polls GitHub, downloads
  artifacts and reports check runs.  It needs no inbound connections.
- The **agent** (`nixy agent`, on aifoundry1) has no GitHub access at
  all.  It boots kernels the controller submits over ssh, through an
  account whose only command is `nixy remote` (submit, status, raw,
  cancel, health), and keeps the reports until the controller fetches
  them; the ssh connection may drop at any time.

Every minute the controller lists completed workflow runs, open pull
requests and new comments, and for each commit not yet tested it

1. downloads the run's `root-riscv64-*` artifact and extracts the
   kernel from the `root-riscv64.tar.gz` in it, the complete root that
   the CI packs; if there is no such artifact or kernel, it does
   nothing more (no check run, no comment),
2. creates a queued check run (`BeagleV-Fire`),
3. submits the kernel to the agent, which copies it over SSH to the
   board's boot partition while the board runs Linux, with a one-shot
   U-Boot script,
4. power-cycles the board with the Matter plug and watches the UART
   until the kernel prints `bootargs is` (pass) or `panic: ` (fail), or
   times out,
5. power-cycles the board back into Linux and completes the check run
   with the verdict and the console.

| verdict | check run |
|-|-|
| the kernel booted | success |
| the kernel panicked or hung | failure |
| no root artifact or no such kernel in it | none |
| the artifact expired before the boot | skipped |
| lab trouble after one retry | neutral |

### Userland tests

With `"userland": true` in the controller's config, the controller also
sends the whole `root-riscv64.tar.gz` (about 150 MB per job).  The CI
packs it (`.github/ci/root.sh`) from the commit it built: the commit's
files with the build's products unpacked over them, the root that
`smoke.sh` boots.  So the agent needs neither git nor GitHub.  The
agent

1. unpacks it into `/var/lib/bvf-lab/userland/roots/<job>`, and adds a
   hook at the end of `rc/bin/termrc.local`,
2. points `/var/lib/bvf-lab/userland/root` at it, which `nixy 9p`
   serves on 10.45.0.1:564 (`bvf-lab-9p.socket`, 9P2000, no
   authentication),
3. boots the kernel with `nobootprompt=tcp fs=10.45.0.1 auth=10.45.0.1
   user=glenda service=terminal`.  The kernel gets an address by DHCP
   and mounts the root.  Once the network is up, the hook runs
   `/usr/glenda/bin/rc/smoke` (the CI's smoke tests, which reach
   example.com) and prints `BVF-LAB-TESTS-PASS <nonce>` or
   `BVF-LAB-TESTS-FAIL <nonce>` on the console.

The console then goes through these stages: `init: starting` (root
mounted), `BVF-LAB-TESTS-START` (tests running), then the result.  The
job fails on a panic, on a `bootargs is` prompt (the root could not be
mounted) or after `userland_timeout` (5m).  The agent keeps only the
latest root.  `nixy 9p` opens the root through an `os.Root`, so
symlinks in a tree cannot reach anything outside it; its sandbox shows
it only the userland directory besides.

A trusted user (OWNER, MEMBER, COLLABORATOR) can comment
`/bvf-lab retest` on a pull request to test its head again; if there
is nothing to test, the lab says so in a reply.

## Layout

- `service/`: the Go module `bvflab`, with three programs: `nixy`, the
  lab; `etsoc1`, for the ET-SoC-1 card; and `bench`, for the benchmarks.
  - `nixy serve`: the controller.
  - `nixy plan`: lists what the controller would queue now; changes
    nothing.
  - `nixy agent`: the agent; `nixy remote` is its ssh command.
  - `nixy boot kernel`: boots a local kernel and prints the console;
    on the controller it goes through the agent.  On aifoundry1 stop
    `bvf-lab-agent` first, since both use the board.
  - `nixy boot -recover`: power-cycles the board into Linux.
  - `nixy boot -userland root-riscv64.tar.gz kernel`: on the
    controller, a userland job by hand.
  - `nixy 9p dir`: the 9P file server for the board's root
    (`internal/rootfs`: plain 9P2000, one request at a time).
  - `nixy qemu [-riscv64 ...]`: the `.github/ci/qemu` launcher of the
    checkout you are in, with the same flags and environment (see
    below).
  - `nixy qemutest [-o dir] [-j n] kernel [test ...]`: the checkout's
    `.github/ci/qemutest.sh` on its `.github/ci/qemutest/*.t` (see
    below).
  - `etsoc1 -firmware fw_jump.bin [-profile et] kernel [check ...]`
    (`cmd/etsoc1`): boots 9maxion on an ET-SoC-1 card's Maxion cores
    and tests it on its console (see below).
  - `etsoc1 -bench out.json ...` and `nixy boot -userland ... -bench
    out.json kernel`: benchmarks on the Maxion and the BeagleV-Fire;
    `bench -compare a.json b.json` (`cmd/bench`) compares them (see
    below).
- `setup/controller/`: setup of the controller (`install.sh`, as root;
  it prints the key that the agent's setup takes).
- `setup/host/`: setup of aifoundry1 (`install.sh key`, as root).
- `setup/board/`: one-time setup of the board (`install-board.sh`,
  `install-hook.sh`, with sudo on the board).
- `TODO.md`: what was left alone on purpose, and known problems.

The agent reaches the board's staging account with its own key and
checks the board's ssh host key.  `install-board.sh` wants `lab.pub`
beside it, a copy of the agent's `/etc/bvf-lab/board_ed25519.pub`
(which the host's `install.sh` makes); no installer writes
`/etc/bvf-lab/board_known_hosts`, so once the board is set up, record
its key on aifoundry1:

    ssh-keyscan -t ed25519 10.45.0.60 >/etc/bvf-lab/board_known_hosts

Build: `cd service && CGO_ENABLED=0 go build ./cmd/nixy`, then install
the binary as `/usr/local/bin/nixy` on aifoundry1.  `go build
./cmd/etsoc1` and `go build ./cmd/bench` make the other two, which are
not installed there: they run where the card is, and where the results
are.

An agent's `/etc/bvf-lab/config.json` from before the CI packed the
root names a `userland_source`, now an unknown setting that stops the
agent: remove it.  The host's `install.sh` removes the file when that is
all it holds.

## How it is built

The GitHub side and the test side meet in one place, `internal/executor`,
and import nothing of each other:

| package | is |
|-|-|
| `internal/controller` | the GitHub side: what to test, one job at a time, and what to tell GitHub about it; `Service` polls and runs, `Runner` takes a job through its life |
| `internal/executor` | the contract between the two: `Inspect` an artifact, `Run` a test, `Recover` the test bed |
| `internal/boardexec` | the executor of the BeagleV-Fire: boots the build's kernel through the agent (or a local board) and judges the console |
| `internal/executor/executortest` | a fake executor, and `Conformance`, the tests every executor must pass |
| `internal/github`, `internal/state` | GitHub's API (`internal/githubtest` fakes the server) and the jobs, kept across restarts |
| `internal/qemu`, `internal/expect` | for the tests of the kernels: starts QEMU machines, and a console to wait on and type into |

`LIFECYCLE.md` is the account of what the controller does and when: the
job's states and its check run, every event it logs and the calls on
GitHub and the executor that come with it, and a trace of each scenario
(a pass, a failure, a retest, a restart, GitHub down, ...).  The traces
are made by Go tests, which fail if the controller does something else.

## Tests

The tests are Go tests.  `cd service && go test ./...` runs all that
need no hardware:

- `internal/controller`: the controller against a fake GitHub and a fake
  executor, and the scenarios of `LIFECYCLE.md`;
- `internal/executor` and `internal/boardexec`: the contract, and the
  boundary (`boundary_test.go` fails if a side imports the other);
- `internal/integration`: the real GitHub client against a fake GitHub
  server, with the real `boardexec` over a fake board;
- `qtest`: the QEMU tests of the kernels and the smoke test, which skip
  unless given `-root` or `-rootfs` (see "The tests as Go tests" below).

## QEMU

The lab keeps no copy of the CI's QEMU launcher or tests: `nixy qemu`
and `nixy qemutest` run the ones in the checkout that holds the current
directory (the nearest one above it with `.github/ci/qemu` or
`.github/ci/qemutest.sh`), so a checkout is tested by its own files.

`nixy qemu` becomes `.github/ci/qemu` with its flags and environment
(`ROOT`, `KERNEL`, `MEM`, `SMP`, `SERIAL`, `SERVICE`), and exits with
QEMU's status.  It boots the binaries at the top of the checkout, with
the checkout's `.github/ci/cpu.nvram`.

`nixy qemutest kernel [test ...]` runs `.github/ci/qemutest.sh` on each
test of the checkout's `.github/ci/qemutest`: the `.t` fragments, named
without the suffix, such as `virt` or `maxion/banks`.  With none named,
the ones for the kernel's file name run: those under `rva20/` for
9rva20, `maxion/` for 9maxion (`maxion/cpuwait` for 9maxioncpuwait), and
the top ones for 9rva23 or any other name.  `nixy qemutest -list` lists
the tests with the comment at the top of each.  Each test is its own
`qemutest.sh` run, `-j n` of them at once, with its logs in
`qemutest.out/NAME.log` (`-o dir`), and an interrupt stops them and
their QEMUs.  The tests need `qemu-system-riscv64`, `expect` and, for
device tree edits, `dtc`; `handoff` needs the `opensbi` package's
firmware.

### The tests as Go tests

`service/qtest` holds the same tests as Go tests, one `Test` function
for each `.t` fragment, in the files `soc_test.go`, `smp_test.go`,
`irq_test.go`, `pci_test.go`, `memory_test.go`, `maxion_test.go` and
`rva20_test.go`.  From `nix/service`:

    go test ./qtest -root DIR -strict
    go test ./qtest -root DIR -run 'TestMaxion|TestCPUType' -keep /tmp/q -v

`DIR` holds `riscv64/9rva23`, `riscv64/9rva20`, `riscv64/9maxion` and
`riscv64/9maxioncpuwait`, as the CI's kernel tarball unpacks (or
`QTEST_ROOT`).  `-keep` leaves each test's console log, device tree and
ELF in a directory; `-strict` (`QTEST_STRICT`) fails a test whose
`qemu-system-riscv64`, `dtc` or kernel is missing instead of skipping it.
`-qemu` names the QEMU to run: it must be 8.2 or later, and an older one
(Ubuntu 22.04's is 6.2) is skipped, or fails under `-strict`, with that
said, instead of failing each test on an option it does not know.
`handoff` is skipped unless the `opensbi` package's `fw_dynamic.bin`
is there.  The tests run in parallel, `-vms` of them (half the CPUs, at
most four) at once, which takes 103 to 113 s on 16 CPUs (three runs)
against 199 s one at a time; more machines at once finish no sooner (93 s
with 8 or 16) and make the harts of a loaded host print out of step.
`ForkWake` and `MaxionSMP`, which time how the harts share the CPU, run
alone first.

`TestSmoke` is the riscv64 part of `.github/ci/smoke.sh`, not a
fragment.  Given `-rootfs FILE` (`QTEST_ROOTFS`), the complete root that
the CI packs as `root-riscv64.tar.gz`, it unpacks the root once for each
of `9rva23` and `9rva23cpuwait`, writes cpurc's last hook
(`cfg/9/cpustart`) as the script does, boots the kernel on that root
over QEMU's virtio-9p with the devices of `.github/ci/qemu`, and waits
for `BATCH-PASS`.  `BATCH-FAIL`, a panic, the machine ending or 15 minutes
without it fail the test.  The smoke test dials example.com, so it needs
the network.  On `fake-root-v0.0.1` (the v0.0.1 release's kernels) both
pass in 27 s, in parallel; with the smoke script changed to fail, both
fail at `BATCH-FAIL`.  The other architectures of `smoke.sh` and the
launcher `.github/ci/qemu` (386, amd64, arm64; KVM, kitty) are still
shell.

A test says what its fragment said, in Go:

    func TestCPUType(t *testing.T) {
    	c := boot(t, rva23, qemu.Machine{SMP: 2})
    	c.RC()
    	c.Has("cat /dev/cputype", "riscv64 ", "idle wfi, sending IPIs")
    }

`internal/qemu` starts the machine (`Machine` has the fragment's
variables as fields), edits its device tree (`DTS`: `Replace`, `Sub`,
`Delete`, `InsertAfter`, `Add`, ... each failing the test when it
matches nothing) and wraps a raw kernel in an ELF to load it at
`LoadAt`; `internal/expect` is the console (`Want`, `Send`, `RC`, `Run`,
`Has`, `Lacks`, the Tcl procs of the same names, failing the test at the
line that waited in vain, with the QEMU command line and the end of the
console in the log).  Nothing is imported: `go.mod` has no
requirements, and `dtc` compiles the device tree as in the fragments.

The Go tests were checked against the fragments on the same kernels:
the same 44 tests pass (the one that needs OpenSBI 1.7 is skipped, as
the shell's fails without it), the three ELFs are byte for byte those
of the Python wrapper, and the 27 device trees are the same text and,
compiled with QEMU's random `rng-seed` fixed, the same bytes.  With the
kernels of the wrong board in `DIR` they fail at the test's own line.

## ET-SoC-1

`internal/etsoc1` boots 9maxion on the Maxion cores of an Esperanto
ET-SoC-1 PCIe card and tests it, from the machine its UARTs are
plugged into (the Maxion's console, `/dev/ttyUSB3`, and the service
processor's, `/dev/ttyUSB1`, which is only logged):

    etsoc1 -firmware fw_jump.bin riscv64/9maxion
    etsoc1 -profile et -firmware fw_jump.bin riscv64/9maxion

It generates the device tree (the GiB at 0x8600000000, or with `-all`
all 32 GiB but the firmware's; `-harts`, `-bootargs`) and compiles it
with `dtc`; over ssh to the card's host (`-host`, default
`root@esperanto-soc5`) it checks that no SDK workload runs, stages
OpenSBI's `fw_jump.bin` (`-firmware`, required), the kernel, the tree
and a zeroed configuration page in a temporary directory, checks their
sha256 there and runs `et-maxion boot`, which stops the cores, writes
the images into the card's DRAM and starts them.  The console, opened
exclusively before the boot, gets the checks of a profile
(`-profile`).  The default, `basic`, is one check, `boot`: OpenSBI
starts the kernel, bootrc prompts and `!rc` starts the shell.  It
assumes nothing of the kernel, so any 9front kernel for the card can
pass it.  The `et` profile is what the Maxion port must do
(`etsoc1 -list -profile et`): the boot (Sv48, the kernel at
0x8600000000, 1000 MHz cores, every hart online) and harts, `cputype`
on each hart, the device tree, the clock, memory, `regs` from
qemutest (a process's sstatus stays the kernel's), a long typed line,
`smp`, `forkwake` (wired forks on every hart at once take less than
ten times as long as on one) and `fpswitch` from qemutest's tests.
The checks share one boot, run in order and stop at the first
failure.  Typing is one byte every `-type-delay` (30 ms):
the polled console loses faster input.  At the end the Maxion is
stopped (`-keep` leaves 9front running).  Logs go to `etsoc1.out/`:
`console.log`, `sp.log`, `et-maxion.log` and the `maxion.dts` booted.
`-guard cmd` runs a local check before touching the card.

The QEMU side of the Maxion is `nixy qemutest riscv64/9maxion`.

## Benchmarks

`internal/bench` compares cores: the Maxion's against the BeagleV-Fire's
U54s.  The benchmarks (`bench -list`) use only what a 9front
kernel's RAM disk has (awk, dd, rc), so they run at the Maxion's
console right after boot and, on the BeagleV-Fire, as the test of a
userland job.  They are an rc script (`bench -script`):

- awk loops of integer and floating point arithmetic, awk doubling and
  comparing 16 MiB strings (malloc, memmove, memcmp), dd from
  `/dev/zero` a MiB at a time (the kernel's memset), dd through a pipe,
  one-byte dd (system calls), rc forking subshells; and `sleep 5`, a
  check of the system's clock against the host's.
- Each runs first as one copy wired to hart 0, then, after all have,
  as one copy wired to each hart at once.  A copy is a new rc that
  forks its environment and writes `wired h` to its `/proc` ctl
  file; its children inherit that.  Before the benchmarks the script
  checks that wiring works: system calls made wired to the first hart
  and to the last must be counted on that hart in `/dev/sysstat`, and
  made wired to every hart at once, on every hart, in less than twice
  the time one hart takes.
- Each prints its `/dev/time` before and after and its output, which
  must be the expected result on every copy.

The run writes the results as JSON and prints them: seconds, the
host's seconds, the rate (work of all copies per second) and, on all
harts, the scaling (how many harts' worth of work got done):

    etsoc1 -firmware fw_jump.bin -bench maxion.json riscv64/9maxion
    nixy boot -userland root-riscv64.tar.gz -bench bvf.json 9bvf
    bench -compare maxion.json bvf.json

The comparison gives how many times faster the first is, and that per
hart and clock cycle, using the MHz in `/dev/cputype` (rva23 kernels
before the commit "rva23: measure the cpu clock" print 0 there; give
the rates with `-mhz a,b`).  Forks on all harts at once are about 100
times slower than on one, on both 9maxion and 9bvf (December 2026), so
`fork` does only 200 and each Maxion benchmark may take 10 minutes.  Name
benchmarks after the kernel to run only those.  On the BeagleV-Fire
the script reaches the agent with the job (`test.rc` in the
submission), goes into the root as `/rc/bin/bvf-lab-test` and runs
instead of the configured test; the job's timeout (5 minutes) bounds
the boot and all the benchmarks.  Use a userland whose awk, dd and rc
are the Maxion kernel's, for the comparison to be of the cores alone.

## The GitHub App

Create an app owned by the organization, with no webhook, and these
repository permissions:

- Actions: read (runs, artifacts)
- Checks: read and write
- Pull requests: read
- Issues: read and write (retest comments, replies, reactions)
- Metadata: read

Install it on the repository only, generate a private key, and give
it to the controller's `install.sh`.  Then, on the controller:

    vi /etc/bvf-lab/config.json     # app_id, kernel
    sudo -u bvflab -H nixy plan  # check credentials and the plan
    systemctl enable --now bvf-lab
    journalctl -fu bvf-lab

`config.json` needs `repo`, `app_id` (the client ID or the app ID) and
`kernel` (the kernel's path in the tarball, e.g. `riscv64/9bvf`), and
`agent` and `agent_proxy` to reach the agent; see
`service/internal/config/config.go` for the other settings and their
defaults.  To make the check required, add `BeagleV-Fire` to the branch
protection rules once it has reported.

## Trying it without GitHub

`cmd/fakegh` serves an in-memory GitHub with one completed run whose
artifact holds a given kernel, and prints the check runs it receives:

    fakegh /tmp/9bvf10 &      # listens on 127.0.0.1:8099
    # config.json with "api_url": "http://127.0.0.1:8099", "app_id": "1",
    # "installation_id": 1, any RSA key as private_key, its own state_dir
    sudo -u bvflab nixy serve -config dry.json

## Files

- Controller, `/var/lib/bvf-lab/state.json`: jobs; delete it to forget
  them (commits already reported are not reported again).
- Controller, `/var/lib/bvf-lab/logs/`: raw and timestamped console of
  each job.
- Agent, `/var/lib/bvf-lab/spool/`: submitted jobs, kept for a week,
  and the board's health.
- Agent, `/var/lib/bvf-lab/userland/`: `roots/<job>` and the served
  `root` link.
- On the board, `/boot/firmware/bvf/`: the staged kernel, the device tree
  and the one-shot `ci.scr`; `/boot/firmware/boot.scr.stock` is the
  original boot script.
