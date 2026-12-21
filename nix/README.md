# nixy

This is the former bvf-lab tool. Its executable is named `nixy`, not
`nix`, which is the Nix package manager's: the two are unrelated. Check
the destination before installing: the setup scripts use
`/usr/local/bin/nixy`. The controller installer refuses to overwrite a
different file there, including an older version of this program;
inspect and replace it deliberately when upgrading. Before the rename
the program was installed as `/usr/local/bin/nix`: the installers leave
that file, which may be another program's, and the units no longer run
it; remove it by hand once they run `nixy`.

Boots the riscv64 kernels that the `kernel.yml` workflow of a GitHub
repository builds on a BeagleV-Fire, and reports each as a check run on
the commit.

The lab is split in two so that the GitHub App's key stays off the
machine next to the board:

- The **controller** (`nixy serve`, on a trusted machine) holds the
  App's key and does all the GitHub work: it polls GitHub, downloads
  artifacts and reports check runs.  It needs no inbound connections.
- The **agent** (`nixy agent`, on the host next to the board) has no GitHub access at
  all.  It boots kernels the controller submits over ssh, through an
  account whose only command is `nixy remote` (submit, status, raw,
  cancel, health), and keeps the reports until the controller fetches
  them; the ssh connection may drop at any time.

Every minute the controller lists completed workflow runs, open pull
requests and new comments, and for each commit not yet tested it

1. downloads the run's artifact named `artifact_prefix`, such as
   `root-riscv64-*`, and extracts `kernel` from the `tarball` in it,
   such as `root-riscv64.tar.gz`, the complete root that the CI packs;
   if there is no such artifact or kernel, it does nothing more (no
   check run, no comment),
2. creates a queued check run (`check_name`),
3. submits the kernel to the agent, which copies it over SSH to the
   board's boot partition while the board runs Linux, with a one-shot
   U-Boot script,
4. power-cycles the board with its power units and watches the UART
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
sends the whole tarball (about 150 MB per job for riscv64).  The CI
packs it, in the step "Pack the root" of `kernel.yml`, from the commit
it built: the commit's files with the build's products unpacked over
them, the root that the smoke tests (`service/qtest`) boot.  So the
agent needs neither git nor GitHub.  The agent

1. unpacks it into `/var/lib/nixy/userland/roots/<job>`, and adds a
   hook at the end of `rc/bin/termrc.local`,
2. points `/var/lib/nixy/userland/root` at it, which `nixy 9p`
   serves on the board's `root_addr`, port 564 (`nixy-9p.socket`,
   9P2000, no authentication),
3. boots the kernel with `nobootprompt=tcp fs=ADDR auth=ADDR
   user=glenda service=terminal`, ADDR the `root_addr`, or with the
   board's `userland_boot_args`.  The kernel gets an address by DHCP
   and mounts the root.  Once the network is up, the hook runs
   `/usr/glenda/bin/rc/smoke` (the CI's smoke tests, which reach
   example.com) and prints `NIXY-TESTS-PASS <nonce>` or
   `NIXY-TESTS-FAIL <nonce>` on the console.

The console then goes through these stages: `init: starting` (root
mounted), `NIXY-TESTS-START` (tests running), then the result.  The
job fails on a panic, on a `bootargs is` prompt (the root could not be
mounted) or after `userland_timeout` (5m).  The agent keeps only the
latest root.  `nixy 9p` opens the root through an `os.Root`, so
symlinks in a tree cannot reach anything outside it; its sandbox shows
it only the userland directory besides.

A trusted user (OWNER, MEMBER, COLLABORATOR) can comment
`/nixy retest` on a pull request to test its head again; if there
is nothing to test, the lab says so in a reply.

## Layout

- `service/`: the Go module `nixy`, with two programs: `nixy`, the
  lab, and `bench`, for the benchmarks.
  `.github/workflows/nixy.yml` vets and tests the module on each push
  and builds the two for Linux and macOS, amd64 and arm64: the
  artifacts `nixy-OS-ARCH-SHA.zip` of the run, each a directory
  `nixy-OS-ARCH` of the two.  The serial ports and the 9P server have
  code for Linux and macOS only.
  - `nixy serve`: the controller.
  - `nixy plan`: lists what the controller would queue now; changes
    nothing.
  - `nixy agent`: the agent; `nixy remote` is its ssh command.
  - `nixy boot kernel`: boots a local kernel on the configuration's
    `target` and prints the console; on the controller that is the
    agent's board.  On the agent's host stop `nixy-agent` first, since both
    use the board.
  - `nixy boot -target NAME kernel` and `nixy boot -list`: the same on
    another machine of the configuration, a QEMU, an ET-SoC-1 card or
    another U-Boot board (see `BOOT.md`).
  - `nixy boot -target qemu-amd64 [-i] [-set key=value ...]`: boots
    the checkout that nixy runs in on QEMU, as it is built (see
    "QEMU"); `-set help` lists a target's keys.
  - `nixy boot -i`: gives the console to the terminal instead of
    judging it, on any target whose console can be typed at; `^]`
    leaves.
  - `nixy boot -recover`: power-cycles the board into Linux.
  - `nixy boot -userland root-riscv64.tar.gz kernel`: on the
    controller, a userland job by hand.
  - `nixy 9p dir`: the 9P file server for the board's root
    (`internal/rootfs`: plain 9P2000, one request at a time).
  - `nixy boot 9p://host/amd64/9pc64`: boots a kernel read from a 9P
    server (`internal/ninep`), on the server's tree as its root where
    the target can mount one over the network (see `BOOT.md`).
  - `nixy build [-C dir] ARCH amd64.tar.gz`: builds an architecture's
    userland and kernels in an amd64 QEMU guest, as `kernel.yml` does
    (see "QEMU").
  - `nixy boot -target et -set firmware=fw_jump.bin [-check et]
    kernel [check ...]`: boots 9maxion on an ET-SoC-1 card's Maxion
    cores and runs a profile's checks at its console; `nixy boot
    -target et -i image.elf` boots an ELF image alone (see below).
  - `nixy boot -target et -bench out.json ...` and `nixy boot
    -userland ... -bench out.json kernel`: benchmarks on the Maxion and
    the BeagleV-Fire;
    `bench -compare a.json b.json` (`cmd/bench`) compares them (see
    below).
- `setup/controller/`: setup of the controller (`install.sh`, as root;
  it prints the key that the agent's setup takes).
- `setup/host/`: setup of the agent's host (`install.sh key`, as root),
  from its `labs.json`.
- `setup/board/`: one-time setup of a BeagleV-Fire (`install-board.sh
  address/prefix`, `install-hook.sh`, with sudo on the board).

Nothing in `setup` is a lab's: the installers read the lab's
`/etc/nixy/labs.json` with `nixy config` (see "Configuration") or take
it as arguments, and what is the lab's own hardware or network, the
units that switch the board's power and the program of an agent's ssh
`proxy`, the lab installs (see "Power").
- `BOOT.md`: the styles of boot (the board, QEMU, the ET-SoC-1 card),
  the targets of the configuration, and how to add a board.
- `TODO.md`: what was left alone on purpose, and known problems.

The agent reaches the board's staging account with its own key and
checks the board's ssh host key.  `install-board.sh` wants `lab.pub`
beside it, a copy of the agent's `/etc/nixy/board_ed25519.pub`
(which the host's `install.sh` makes); no installer writes
`/etc/nixy/board_known_hosts`, so once the board is set up, record
its key on the agent's host (the host's `install.sh` prints the
command until it is there):

    ssh-keyscan -t ed25519 BOARD >/etc/nixy/board_known_hosts

Build: `cd service && CGO_ENABLED=0 go build ./cmd/nixy`, then install
the binary as `/usr/local/bin/nixy` on the agent's host, before its
`install.sh`, which runs it.  `go build
./cmd/bench` makes the other, which is not installed there: it runs
where the results are.

## Configuration

Everything that is a lab's and not nixy's, its hosts, serial ports,
power units, addresses and the board that its check runs are for, is in
one file that no installer writes: `~/.config/nixy/labs.json` if there is
one, else `/etc/nixy/labs.json`; `-config` names another.  Its machines
are `targets`, of the styles of `BOOT.md`, and `target` names the one
that the service or the agent uses and that `nixy boot` boots by default.
The keys and their defaults are in `service/internal/config`
(`config.go`, the file's; `lab.go`, a board's) and in the styles of
`service/internal/target`; `nixy boot -target NAME -set help` lists a
target's.

The agent's names its board:

    {
      "target": "bvf",
      "targets": {
        "bvf": {"style": "uboot", "serial": "/dev/serial/by-id/usb-FTDI-...",
                "board_host": "nixy@BOARD", "power_unit": "bvf-power@%s.service",
                "root_addr": "HOST"}
      }
    }

The controller's has the GitHub side, and the agent as its target:

    {
      "repo": "OWNER/9front",
      "app_id": "...",
      "installation_id": 1,
      "kernel": "riscv64/9bvf",
      "check_name": "BeagleV-Fire",
      "artifact_prefix": "root-riscv64-",
      "tarball": "root-riscv64.tar.gz",
      "userland": true,
      "target": "lab",
      "targets": {
        "lab": {"style": "agent", "host": "nixy@AGENT",
                "proxy": "ssh -W %h:%p jump-host"}
      }
    }

`nixy config [-target NAME] KEY` prints a key, and `nixy config` the
path of the file that nixy reads.  `repo`, `app_id`, `kernel`,
`check_name`, `artifact_prefix`, `tarball` and `target` are required of
the service; `userland` needs a target that
boots a root, an agent.  The service holds `state_dir/serve.lock`, and
the lock of its target if it has one; the agent holds its board's
(`lock-NAME`, or the stanza's `lock`).

A host set up before the configuration was `labs.json` has
`/etc/nixy/config.json`, whose board keys were the file's own and whose
board's serial port, host, power unit and userland command line, the
check name, artifact prefix and tarball were defaults in the code: move
them into a stanza and into `labs.json` as above, and remove the old
file.

## Power

The board's `power_unit`, such as `bvf-power@%s.service`, names the two
systemd units that switch it, with `on` and `off` for `%s`: oneshot
units, run as root, that fail unless the board's power has switched.
They are the lab's: a relay, a smart plug, a PDU.  The host's
`install.sh` lets the agent start those two and no other (polkit,
`50-nixy.rules`), and warns while they are not installed.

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
| `internal/qemu`, `internal/expect`, `internal/kcheck` | for the tests of the kernels: starts QEMU machines (a RISC-V `Machine` with an edited device tree; a `Boot`, a kernel on its root, as `nixy boot` starts it), a console to wait on and type into, and checks of the console that the QEMU tests and the ET-SoC-1's share |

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
- `internal/boot`, `internal/target`, `internal/board`, `internal/qemu`
  and `internal/etsoc1`: the engine of a boot and each style of it, with
  fakes for the machines (a pty for the console, a script for QEMU and
  for `et-maxion`), and the targets that a configuration names;
- `qtest`: the QEMU tests of the kernels and the smoke tests, which skip
  unless given `-root` or `-roots` (see "QEMU" below).

## QEMU

The CI tests the kernels on QEMU with the Go tests of `service/qtest`:
the smoke tests of 386, amd64, arm64 and riscv64, and the machines of
the RISC-V kernel tests (device trees, harts, RAM banks, PCIe, the
Maxion).  The CI's shell and Tcl scripts that did it are gone;
`nixy boot` is the launcher that a developer runs.  Its targets
`qemu-386`, `qemu-amd64`, `qemu-arm64` and `qemu-riscv64` need no
configuration: they boot the binaries at the top of the 9front checkout
that holds the working directory, with nixy's own nvram (the test
credentials, `internal/qemu/cpu.nvram`), and the root's kernel
(`amd64/9pc64` and the like) unless one is named:

    nixy boot -target qemu-amd64 -i
    nixy boot -target qemu-riscv64 -i -set smp=4 -set mem=2G riscv64/9rva23
    nixy boot -target qemu-amd64 -i -set display=kitty -set kitty_scale=2
    nixy boot -target qemu-amd64 -i -set cpuwait=true

`-set key=value` sets a key of the target's stanza, over its
configuration (`cpuwait`, `no_net`, `smp`, `mem`, `service`, `display`
`vga`, `kitty` or `kitty-uart`, `kitty_emu`, `kitty_scale`, `serial`,
`root`, `kernel`...); `-set help` lists the keys with their values and
what they do.  Without `-i` the console is judged as a job's is, by the
shell's prompt.  `qemu.Boot` makes the command, and `TestLauncher` in
`internal/qemu` holds it to the shell launcher that the CI had,
`.github/ci/qemu` (in the history): `testdata/launcher.json` is that
launcher's command, for each of its options and their combinations, for
every architecture, with and without KVM, or its refusal, recorded with
a QEMU that wrote its arguments out.

`nixy build ARCH amd64.tar.gz` builds an architecture's userland and
kernels, as `kernel.yml` does for each, at the top of a fresh checkout
or in `-C dir`: it makes the checkout a root with the amd64 binaries of
the seed tarball (`kernel.yml`'s is the latest release's), boots it with
`qemu.Boot` as an amd64 cpu server that runs `buildarch ARCH`, with a
CPU per host CPU (`-smp`) and so a mk job each, and packs
the products as `ARCH.tar.gz`.  A guest that prints nothing for 10
minutes (`-idle`), panics or stops is killed, and the build is tried
once more after `git reset --hard` and `git clean -ffdx`; so the seed
must be outside the checkout.  A build that fails is not tried again.

From `nix/service`:

    go test ./qtest -root DIR -strict
    go test ./qtest -root DIR -run 'TestMaxion|TestCPUType' -keep /tmp/q -v
    go test ./qtest -roots DIR -strict -run '^TestSmoke$/^arm64$'

`DIR` of `-root` (or `QTEST_ROOT`) holds `riscv64/9rva23`,
`riscv64/9rva20`, `riscv64/9maxion` and `riscv64/9maxioncpuwait`, as the
CI's kernel tarball unpacks.  `-keep DIR` leaves each test's console
log, device tree and ELF, and the parameters of an arm64 kernel;
`-strict` (`QTEST_STRICT`) fails a test whose QEMU, `dtc`, kernel or
root is missing instead of skipping it.  The tests run the
`qemu-system-*` of the PATH, or of `-qemudir DIR` (`QTEST_QEMUDIR`).
The RISC-V ones must be 8.2 or later, and an older one (Ubuntu 22.04's
is 6.2) is skipped, or fails under `-strict`, with that said, instead of
failing each test on an option it does not know; the x86_64 and aarch64
ones can be any.  `handoff` is skipped unless the `opensbi` package's
`fw_dynamic.bin` is there.  The tests run in parallel, `-vms` of them
(half the CPUs, at most four) at once, which takes 103 to 113 s on 16
CPUs (three runs) against 199 s one at a time; more machines at once
finish no sooner (93 s with 8 or 16) and make the harts of a loaded host
print out of step.  `ForkWake` and `MaxionSMP`, which time how the harts
share the CPU, run alone first.

A machine test says what the machine is and what the console must show:

    func TestCPUType(t *testing.T) {
    	c := boot(t, rva23, qemu.Machine{SMP: 2})
    	c.RC()
    	c.Has("cat /dev/cputype", "riscv64 ", "idle wfi, sending IPIs")
    }

`internal/qemu` starts the machine (`Machine` has the settings that the
test changes), edits its device tree (`DTS`: `Replace`, `Sub`, `Delete`,
`InsertAfter`, `Add`, ... each failing the test when it matches
nothing) and wraps a raw kernel in an ELF to load it at `LoadAt`;
`internal/expect` is the console (`Want`, `Send`, `RC`, `Run`, `Has`,
`Lacks`, failing the test at the line that waited in vain, with the QEMU
command line and the end of the console in the log).  Nothing is
imported: `go.mod` has no requirements, and `dtc` compiles the device
tree.  The tests that the CI used to run as `.github/ci/qemutest/*.t`
fragments are these, one `Test` for each, in `soc_test.go`,
`smp_test.go`, `irq_test.go`, `pci_test.go`, `memory_test.go`,
`maxion_test.go` and `rva20_test.go`; the fragments are in the history
of `.github/ci`, and the Go tests were checked against them on the same
kernels: the same tests pass, the ELFs are byte for byte those that the
fragments' Python made, and the 27 device trees are the same text and,
compiled with QEMU's random `rng-seed` fixed, the same bytes.

### The smoke tests

`TestSmoke` is the CI's smoke job.  For each kernel of the matrix of
`.github/workflows/smoke.yml` (`386/9pc`, `amd64/9pc64` and
`amd64/9pc64cpuwait`, `arm64/9qemu`, `riscv64/9rva23` and
`riscv64/9rva23cpuwait`) it unpacks the architecture's complete root,
the `root-ARCH.tar.gz` that the CI packs (`-roots DIR`, `QTEST_ROOTS`),
once for each kernel, writes cpurc's last hook (`cfg/9/cpustart`),
which runs glenda's `smoke` script, boots the kernel on that root over
QEMU's virtio-9p with the devices of `nixy boot`'s targets (`qemu.Boot`:
KVM where the host has it for the architecture, and otherwise the CPUs
and boards that the shell launcher emulated), and waits for `BATCH-PASS`.
`BATCH-FAIL`, a panic, the machine ending or ten minutes without it
fail the test, and so does a `-run` that names none of the smoke tests.
The subtests are named `TestSmoke/ARCH/KERNEL`, as the job runs them.
The smoke test dials example.com, so it needs the network.  On the
v0.0.1 release's roots all six pass in 54 s, four machines at a time
(27 s alone for 386 and amd64 with KVM); with the smoke script changed
to fail, they fail at `BATCH-FAIL`.

## ET-SoC-1

`internal/etsoc1` boots 9maxion on the Maxion cores of an Esperanto
ET-SoC-1 PCIe card and tests it, from the machine its UARTs are
plugged into (the Maxion's console and the service processor's, which
is only logged).  The card is a stanza of style `etsoc1` in the
configuration, with its host and those UARTs (see `BOOT.md`):

    nixy boot -target et -set firmware=fw_jump.bin -check basic riscv64/9maxion
    nixy boot -target et -set firmware=fw_jump.bin -check et riscv64/9maxion

It generates the device tree (the GiB at 0x8600000000, or with `-set
all=true` all 32 GiB but the firmware's; `-set harts=N`, `-bootargs`)
and compiles it with `dtc`; over ssh to the card's host (`-set
host=...`) it checks that no SDK workload runs, stages OpenSBI's
`fw_jump.bin` (`-set firmware=...`), the kernel, the tree and a zeroed
configuration page in a temporary directory, checks their sha256 there
and runs `et-maxion boot`, which stops the cores, writes the images
into the card's DRAM and starts them.  A boot fails at once if its
report has a `TRAP:` line: a hart faulted in the boot stub, before the
image set its own trap vector, so what it jumped to was not code
(`mepc` says where).  The console, opened exclusively before the boot,
gets the checks of a profile (`-check`),
those named after the kernel or all of them.  `basic` is one check,
`boot`: OpenSBI starts the kernel, bootrc prompts and `!rc` starts the
shell.  It assumes nothing of the kernel, so any 9front kernel for the
card can pass it.  The `et` profile is what the Maxion port must do
(`nixy boot -target et -check et -list`): the boot (Sv48, the
kernel at 0x8600000000, 1000 MHz cores, every hart online) and harts,
`cputype` on each hart, the device tree, the clock, memory, `regs` (a
process's sstatus stays the kernel's), a long typed line, `smp`,
`forkwake` (wired forks on every hart at once take less than ten times
as long as on one) and `fpswitch`, all from the QEMU tests of `qtest`
(`internal/kcheck`).  The checks share one boot, run in order and stop
at the first failure; `nixy boot` exits 1 if one did not pass.
Without `-check`, the boot is judged by its markers, bootrc's prompt,
as on any target, and `-i` gives the console to the terminal.  Typing
is one byte every `type_delay` (30 ms): the polled console loses
faster input.  At the end the Maxion is stopped (`-set keep=true`
leaves 9front running).  Logs go to `state_dir/NAME/` (`out`):
`console.log`, `sp.log`, `et-maxion.log` and the `maxion.dts` booted.
`-set guard=cmd` runs a local check before touching the card.  The
built-in target has no lock; a stanza's has one, as for any card.

A kernel that begins with an ELF header is booted alone instead: it is a
program for the Maxion's M-mode that needs no firmware, such as
TamaGo's `kotama`, so there is no OpenSBI, tree or command line, only
the image, at the addresses of its program headers and entered at its
entry by all four harts, or `-set harts=N` (`nixy boot -target et -i
kotama-maxion.bin`; the `.elf` it was linked to is as good).  Nothing
prints bootrc's prompt, so without `-i` give a `pass` marker, as in
`-set 'pass=["tamago/riscv64"]'`.  `-check` and `-bench` are for 9front
and refused, as are the keys of 9front's device tree.

The QEMU side of the Maxion is `go test ./qtest -root DIR -run Maxion`.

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

    nixy boot -target et -set firmware=fw_jump.bin -bench maxion.json riscv64/9maxion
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
submission), goes into the root as `/rc/bin/nixy-test` and runs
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

    vi /etc/nixy/labs.json     # see "Configuration"
    sudo -u nixy -H nixy plan  # check credentials and the plan
    systemctl enable --now nixy
    journalctl -fu nixy

`labs.json` needs the keys of "Configuration": `app_id` is the client
ID or the app ID, and `kernel` the kernel's path in the tarball.  See
`service/internal/config/config.go` for the other settings and their
defaults.  To make the check required, add `BeagleV-Fire` to the branch
protection rules once it has reported.

## Trying it without GitHub

`cmd/fakegh` serves an in-memory GitHub with one completed run whose
artifact holds a given kernel, and prints the check runs it receives:

    fakegh /tmp/9bvf10 &      # listens on 127.0.0.1:8099
    # dry.json, a labs.json with "repo": "owner/9front",
    # "api_url": "http://127.0.0.1:8099",
    # "app_id": "1", "installation_id": 1, any RSA key as private_key,
    # its own state_dir, and a target
    sudo -u nixy nixy serve -config dry.json

## Files

- Controller, `/var/lib/nixy/state.json`: jobs; delete it to forget
  them (commits already reported are not reported again).
- Controller, `/var/lib/nixy/logs/`: raw and timestamped console of
  each job.
- Agent, `/var/lib/nixy/spool/`: submitted jobs, kept for a week,
  and the board's health.
- Agent, `/var/lib/nixy/userland/`: `roots/<job>` and the served
  `root` link.
- Controller, `/var/lib/nixy/serve.lock`: held while the service runs.
- Where `nixy boot` or the agent runs, `/var/lib/nixy/lock-NAME`: held
  while a boot or the agent uses a target that is hardware, and
  `NAME/`, the logs of the last boot of an ET-SoC-1 target.
- On the board, `/boot/firmware/bvf/`: the staged kernel, the device tree
  and the one-shot `ci.scr`; `/boot/firmware/boot.scr.stock` is the
  original boot script.
