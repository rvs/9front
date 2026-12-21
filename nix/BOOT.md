# Styles of boot

A kernel is booted on machines that have little in common: a board that
U-Boot starts, an emulator, a PCIe card whose cores a host releases from
reset.  What differs is how the kernel gets there and how the machine is
started and stopped.  What is the same is reading its console, judging
it, and the log, the times and the verdict of the report.  A *style of
boot* is the first half, as code; a *target* is a style with the
parameters of one machine; `nixy boot` boots any target by name:

    nixy boot -list
    nixy boot -target vm kernel
    nixy boot -target et -bootargs 'console=0 user=glenda' kernel
    nixy boot -target et -set firmware=fw_jump.bin -check et kernel
    nixy boot -target et -i kotama-maxion.bin    # an ELF image, alone
    nixy boot kernel                # the configuration's target
    nixy boot -target vm 9p://fs/amd64/9pc64   # and on the root of fs

## The life of a boot

A style is a `boot.Machine` (`internal/boot`).  `Prepare` takes the
machine for one job and returns a `Boot`; `boot.Run` does the rest, the
same for every style:

    Prepare   claim the machine, open its console, put the images where
              the machine will find them; the machine is not running
    Start     run the kernel; the console is being read already, since a
              machine prints as soon as it runs
    watch     feed the console's lines to a judge until it decides, the
              time runs out, or the machine closes its console
    Stop      end the boot and bring the machine back to rest; say
              whether it can boot again, and why not
    Close     free what Prepare took: the console, a process, files

Failing in `Prepare` leaves nothing behind.  `Close` runs whatever
happened; `Stop` only when the boot was watched to its end.  A machine
that is left in an unknown state is brought to rest by `Recover` (`nixy
boot -recover`).

What a `Boot` holds besides the three functions: the `Console` (anything
with `ReadTimeout`: a serial port, a pty, a process's output), `Input`
for a machine that can be typed at, the `Timeout` of the boot and how
long the console is read after the verdict (`Linger`, for a panic's
dump), and the `Judge`, which defaults to `console.NewDirect` with the
job's markers.  A `Job` carries the kernel; a nonce, which a machine
that can (the board's `ci.scr`) prints on the console, so that the
output of another boot is not taken for this one; a raw log; and what
replaces the machine's own for this job: `BootArgs`, `Pass` and `Fail`,
`Timeout`.  A tarball of a root (`Userland`) and a script (`Script`)
are for a machine that has a place to run them; the others ignore them.

`boot.Run` judges the console by its markers: the job's, else the
target's, else the style's (`boot.Markers`).  `boot.Drive` is for tests
that type at the console and wait for what it prints: it prepares the
machine, starts it while the test runs, and stops it when both are
done.  `boot.RunChecks` drives a boot with checks (`boot.Check`), in
order, up to the first that fails: those of a target's profile, which
`nixy boot -check` runs, the ET-SoC-1's.  `boot.Runner` is what boots jobs, a
`Machine` under `Run` (`boot.Runs`) or an agent that has one in another
host: the executor of GitHub's check runs takes a `Runner`.

## The styles

|               | `uboot`                                | `qemu`                                  | `etsoc1`                              |
|---------------|----------------------------------------|-----------------------------------------|---------------------------------------|
| machine       | a board, powered by a relay            | a QEMU process                          | the Maxion cores of a PCIe card       |
| code          | `internal/board`                       | `internal/qemu` (`Target`)              | `internal/etsoc1` (`Target`)          |
| Prepare       | clears and stages the kernel and `ci.scr` over ssh, powers off, waits for the board to settle | unpacks the root, writes the kernel, makes the command line | the card must be free; opens the console exclusively, logs the service processor, makes the device tree |
| Start         | power on; U-Boot runs `ci.scr`         | runs QEMU                               | `et-maxion boot` over ssh             |
| Stop          | power-cycles the board into Linux      | ends the process                        | `et-maxion stop` unless `keep`        |
| console       | the board's serial port                | QEMU's stdout                           | the Maxion's UART                     |
| judge         | classifier: HSS, U-Boot, kernel stages | direct: the kernel's first byte         | direct                                |
| default pass  | `bootargs is`                          | `^% $`, the shell's prompt              | `bootargs is`                         |
| a job's root  | only through an agent                  | unpacked and mounted over virtio-9p     | none: the kernel has a RAM disk       |
| lock          | `state_dir/lock-NAME`                  | none                                    | `state_dir/lock-NAME`                 |

A fourth style, `agent`, is a `uboot` board of another host, which the
nixy agent there boots: the jobs are spooled to it over ssh, and it
judges them by the board's own keys, in its configuration.

The *judge* is where the styles differ most: a board prints the boot
ROM's and U-Boot's text before the kernel's, so its classifier follows
the stages and tells a lab fault (U-Boot did not load the kernel) from
a kernel's; a machine that starts the kernel itself says that whatever
it prints first is the kernel's, and a machine that prints nothing is
the lab's fault (`console.NewDirect`).

## Targets in the configuration

The configuration is one file, `~/.config/nixy/labs.json` if there is
one, else `/etc/nixy/labs.json`; `-config` names another.  Nothing of a
lab is in the code: its machines are the file's `targets`, a name each,
with a `style` and the keys of that style, and `target` names the one
that `nixy boot` boots unless `-target` says otherwise, and that the
service and the agent use:

    {
      "target": "bvf",
      "targets": {
        "vm": {"style": "qemu", "arch": "riscv64",
               "root": "/srv/root-riscv64.tar.gz", "mem": "1G", "smp": 2},
        "et": {"style": "etsoc1", "host": "root@card-host",
               "console": ":/dev/ttyUSB3", "sp": ":/dev/ttyUSB1",
               "firmware": "/srv/fw_jump.bin", "harts": 4},
        "bvf": {"style": "uboot", "serial": "/dev/serial/by-id/usb-FTDI-...",
                "board_host": "nixy@board-host",
                "power_unit": "bvf-power@%s.service",
                "root_addr": "HOST"},
        "lab": {"style": "agent", "host": "nixy@lab-host"}
      }
    }

The shape is checked when the file is read (lowercase names, a style),
the keys when the target is found, strictly: a key that the style lacks
is an error that names it.  Paths are the files' own, not relative to
the configuration.

`uboot`: the keys of a board (`serial`, `baud`, `board_host`, `ssh_key`,
`known_hosts`, `board_dir`, `dtb`, `power_unit`, `boot_args`, `load_cmd`,
`kernel_addr`, `fdt_addr`, `off_time`, `job_timeout`, `linger`,
`linux_timeout`, `recover_tries`, `linux_ready`, `pass`, `fail`,
`root_addr`, `userland_boot_args`).  `serial`, `board_host` and `power_unit` are
required, because they say which board it is; the defaults of the others
are those of a BeagleV-Fire that `setup/board` prepared.
`root_addr` is the host's IPv4 address on the board's network, where
`nixy 9p` serves the root of the agent's userland jobs, and
`userland_boot_args` their command line, which mounts it (by default
`nobootprompt=tcp fs=` and `auth=` the `root_addr`); an agent whose
board has neither runs kernel-only jobs only.  Each stanza is a whole board: its own
staging account, ssh key, power unit and serial port.

`agent`: `host` (required: the ssh destination of the agent's account),
`key` and `known_hosts` (`/etc/nixy/agent_ed25519`,
`/etc/nixy/agent_known_hosts`), `proxy` (an ssh `ProxyCommand`) and
`timeout` (20m, from submission to report).  The board's keys are the
agent's, in its own configuration.

`qemu`: `arch` (required: `386`, `amd64`, `arm64` or `riscv64`), `root`
(a directory, used in place, or a `.tar.gz` of one, unpacked for each
job; a job's `-userland` replaces it), `kernel` (booted when a job has
none; the root's `ARCH/9pc`, `9pc64`, `9qemu` or `9rva23`), `binary`,
`nvram` (nixy's, of the test credentials, if none), `service`, `mem`,
`smp`, `no_net`, `accel`, `cpuwait` (the root's `...cpuwait` kernel, a
cpu server that waits for its root on the host's port 17019),
`display` (`vga`; `kitty` or `kitty-uart`, which need `-i`),
`kitty_emu`, `kitty_scale`, `serial`, `dir` (where each job's files
go), `boot_args` (the whole command line, replacing the one that the
other keys make), `pass`, `fail`, `timeout` (3m), `linger` (1s).

`etsoc1`: `host` and `console` (required: the card's host and the
Maxion's UART), `firmware` (OpenSBI's `fw_jump.bin`, for a kernel that
is not an ELF image; it is read when the target is opened, not when it
is found), `ssh`, `sp`, `baud`, `type_delay` (30ms), `busy`, `guard`,
`keep`, `dtb` (a device tree to boot with, instead of the one made from
the layout), `all`, `harts`, `boot_args`, `out` (the logs and the
device tree of the last boot; `state_dir/NAME`), `pass`, `fail`,
`timeout` (2m), `linger`.

A kernel that begins with an ELF header is not 9front's, which begins
with the code that OpenSBI jumps to, but a program that runs on the
Maxion's cores in M-mode with no firmware, such as TamaGo's `kotama`.
It is booted alone: no OpenSBI (`firmware` is not used), no device tree
and no command line, so `-bootargs` is refused, and so are the keys of
the tree, `dtb`, `all` and `boot_args`.  nixy lays the segments of the
ELF out at their physical addresses (an image that is laid out so
already is its own), which must be in the card's DRAM above the
firmware's 128 MiB, 0x8008000000 to 0x8800000000, and runs `et-maxion
boot kernel@BASE --entry ENTRY --harts MASK`, so that the first `harts`
harts, all four by default, start at the entry of the ELF.  Nothing
prints bootrc's prompt, so a boot that is judged needs the `pass` of
the stanza or of `-set`, or the console is taken with `-i`; a `panic: `
still fails.  `-check` and `-bench` are for 9front, and refused.  An ELF that is linked
where 9front's kernel goes, 0x8600200000, such as its `9maxion.elf`
(which is for gdb and kexec), is refused: boot the flat `9maxion`.  A
card that boots both can have two stanzas, which share a `lock`, to
give each its own `pass`.

A serial port, the `uboot` board's `serial` and the card's `console`
and `sp`, is a path on this machine or, as in scp, `HOST:PATH`: the
port `PATH` on the ssh destination `HOST`, such as
`root@card-host:/dev/ttyUSB3`, so that a laptop can drive a card whose
UARTs are plugged into its host; a card's `:PATH` is the port on its
`host`.  nixy runs `sh` there with ssh (the
`ssh` program of a card, without a terminal, with the user's ssh
configuration), which opens the port, takes a `flock` on it if it is
typed at, sets it raw at `baud` with `stty`, drops what it had buffered
and copies it both ways until nixy closes it.  The host needs `sh`,
`stty` and `cat`, and `flock` and `timeout` to keep the port to itself
and to drop stale input.

`nixy boot -target NAME -set help` lists a target's keys, with their
values and what they are for.

Unless the configuration has stanzas of their names, there are also the
targets `qemu-386`, `qemu-amd64`, `qemu-arm64` and `qemu-riscv64`, with
no configuration at all: `qemu` stanzas of only `arch` and `root`, the
9front checkout that holds the working directory.  They are the only
targets built in.

Every style takes `lock`, the name of the file in `state_dir` that is
held while the machine is used.  Boards and cards have one by default
(`lock-NAME`); stanzas that are one machine, such as two layouts of one
card, name the same file; `"lock": ""` is none.

## What `nixy boot` does with a target

    nixy boot [-target NAME] [-set key=value ...] [-bootargs line]
              [-userland root.tar.gz] [-ownroot] [-raw file | -i]
              [kernel | 9p://host[:port]/path[?aname=name]]
    nixy boot [-target NAME] -check PROFILE [...] kernel [check ...]
    nixy boot [-target NAME] [-userland root.tar.gz] -bench file.json [...] kernel [bench ...]
    nixy boot [-target NAME] -recover
    nixy boot [-target NAME] -set help
    nixy boot [-target NAME] -check PROFILE -list
    nixy boot -list

It finds the target (this touches no hardware), with the keys of `-set`
over its stanza's, refuses a flag that the target cannot take, takes
the lock, opens the machine, checks the kernel's format if the style
knows it (the board's U-Boot wants a RISC-V image header), runs the job
and prints the console, the verdict and whether the machine is healthy.
With `-i` it gives the console to the terminal instead, in raw mode,
until `^]` or the machine's end, and then stops the machine as a job's
end does: the board is power-cycled into Linux.  With `-check` it runs
the checks of a profile of the target, those named after the kernel or
all of them, at the console in one boot, prints how each went and
exits 1 if one did not pass; `-raw` gets the console, and `-list`
lists the profile's checks instead.  A `-set` value is
the text, for a key that is a string, and otherwise JSON, or a string
if it is not (`-set smp=2 -set mem=1G -set pass='["ok"]'`).

| flag        | `uboot`      | `agent`                 | `qemu` | `etsoc1` |
|-------------|--------------|-------------------------|--------|----------|
| `-bootargs` | yes          | no (the agent's config) | yes    | yes, unless `dtb` is given or the kernel is an ELF image |
| `-userland` | no           | yes                     | yes    | no       |
| `-bench`    | no           | yes, with `-userland`   | no     | yes, at the console |
| `-check`    | no           | no                      | no     | yes: `basic`, `et` |
| `-set`      | yes          | its own keys only       | yes    | yes      |
| `-i`        | yes          | no                      | yes    | yes      |
| no kernel   | no           | no                      | yes    | no       |

A kernel given as `9p://host[:port]/path` is read from that 9P2000
server, port 564 if none is given, such as `nixy 9p dir` serves: the
file `path` of the tree that the server attaches to, with no
authentication, the tree `aname` if given (`?aname=other`, of letters,
digits and `._+/:@,=-`, which `nixy 9p` ignores) or else its main one.
The kernel then mounts that tree as its root too, by the command line
`nobootprompt=tcp fs=ADDR auth=ADDR`, and `rootspec=name` for an
aname, with ADDR the host's IPv4 address as nixy resolves it, so that it boots on the root
it came from: a `qemu` target leaves out its own root and its
virtio-9p device (and gives the guest 10.0.2.2, the user network's way
to the host, for a loopback address), and a `uboot` board boots a
terminal of glenda's on it, as the agent's userland jobs do.  A kernel
dials port 564 only, so from another port, on a target that cannot
reach a root on the network (`etsoc1`, a `qemu` with `no_net` or
`cpuwait`, `agent`), with `-ownroot`, `-bootargs` or `-userland`, the
kernel boots on the target's own root instead, which nixy says unless
it was asked.

`-bench` with `-userland` runs a script in the booted system, which
needs a hook that only the agent's userland job installs.  On the
ET-SoC-1, which boots from a RAM disk, `-bench` types the benchmarks
at the console after the `basic` profile's boot check.

## Adding a board

1. If the board is booted the way the BeagleV-Fire is (U-Boot reads
   `ci.scr` from a staging directory that the board's Linux writes, a
   relay powers it), it is a stanza of `uboot`, with no code.  The
   board's side is `setup/board`.
2. Otherwise, a package with a type that implements `boot.Machine`, in
   `internal/NAME`.  Decide, for the board:
   - how the images get there (ssh and a staging directory, TFTP, a
     JTAG loader, a card's host, a file for an emulator),
   - how it is started and stopped (a relay, a reset line, a command,
     a process),
   - where its console is, and whether it can be typed at (`Input`),
   - what the console prints before the kernel's, which is the judge:
     `console.NewDirect` if nothing, else a `console.Judge` that knows
     the stages,
   - what it needs to be free (a lock, a check that nobody else uses
     it), and how `Recover` brings it back from a failed boot.

   `Prepare` puts the images in place and opens the console; `Start`
   runs the kernel; `Stop` ends it.  Test it as `internal/qemu`'s and
   `internal/etsoc1`'s tests do, with a fake ssh, a pty for the console
   and a script for the machine: a style's tests need no hardware.
3. `internal/target/NAME.go`: a `Style` with a name, a line of
   documentation and `Parse`, which reads the stanza with
   `config.Decode` (so that a typo names its key) and returns a `Target`
   that says what a job may carry to the machine (`Userland`, `Script`,
   `BootArgs`), how to check a kernel (`Check`), and how to open it.  Add
   it to `Styles`, and a test of its stanza to `target_test.go`.
   `Shared` is true for hardware that one boot at a time may use, which
   locks it by default.

Nothing else knows the style: `nixy boot -list` shows it, `-target`
boots it, and a kernel that boots on it can be tested by hand from a
laptop before it is connected to the lab.

## Deploying and booting

A style that stages images on the machine takes them again for every
boot: the board's `Prepare` stages the kernel over ssh each time, the
card's `Start` loads the firmware and the kernel each time.  Whether to
keep the firmware, an image or a root on the machine between boots, so
that a boot is only a start, was left open.  The place for it is the
step between `Prepare` and `Start`: a style that wants it makes
`Prepare` check, by the sha256 of what is there, that the machine has
what the job needs and put it there if not, so that a boot of the same
images costs nothing.  There is no `nixy deploy` and no interface for
it, since the board's side would have to keep an image of its own (see
`TODO.md`).

## Not done

`TODO.md` has what was left alone on purpose in this part: the agent
serves only the board, the stanzas of `uboot` share nothing, `-list`
does not check a stanza's keys, and only the ET-SoC-1 has checks.
