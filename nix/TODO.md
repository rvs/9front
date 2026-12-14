# TODO

Things looked at and left alone for now, with what each would take, and
problems found and not fixed.

## Left alone on purpose

### The 9P server is as open as the lab network

`nixy 9p` listens on 10.45.0.1:564, a private network between the lab
host and the board, and serves the current job's root to whoever
connects.  The root is a commit's public source and its build, nothing
secret.  Hardening that was worked out and not done:

- `IPAddressDeny=any` and `IPAddressAllow=10.45.0.60`, the board, on
  `bvf-lab-9p.service`, so that no other host on the network can mount
  the root;
- remove the `root` link when a job ends, so that between jobs the server
  has nothing to show;
- bind only the tree that `root` points at into the server's sandbox,
  not the whole userland directory.

### U-Boot and the board's firmware stay as they are

Booting the kernel by netboot, U-Boot fetching it over the board's own
network card instead of the agent staging it through the board's Linux,
would delete the staging path (`internal/stage`, `internal/uimage` and
the board-side scripts and sudoers in `setup/board`), and with it the
failure class of a torn kernel file after a power loss.  It is not done
because:

- the U-Boot in the board predates the vendor's fix of the Ethernet
  device tree, so networking in U-Boot probably needs a firmware update,
  which is a risky operation on the only board;
- a kernel left in a TFTP directory would run again on every reset, so a
  one-shot gate on the lab host is needed, closed as soon as a job ends
  and when the agent restarts.

Nothing to do until a firmware update is allowed, and then it is a study
first: U-Boot's network in place, the memory map, the one-shot gate.

### Controller and agent stay two programs

The controller holds the GitHub App's key and parses what the CI built;
the agent runs on the host with the board, the UART, the plug and the 9P
server, and has no GitHub access.  Putting both on one host would delete
the ssh protocol between them (`internal/agent/client.go`,
`remote.go`, `internal/sshcmd`, the forced-command account and its keys),
but it would put the App's key on the host that runs a pull request's
root.  Revisit if the key goes away, or when it is known who has access
to the lab host and what else runs there.

### Targets other than the board go as far as `nixy boot`

`nixy boot -target` boots the QEMU, the ET-SoC-1 and further U-Boot boards
(`BOOT.md`), and nothing else uses them: the controller and the agent
serve the one board that the configuration's own keys describe.  What
each would take:

- **The service and the agent for a second machine.**  A check run for
  the card or for a second board needs the agent to name the target a job
  is for and to hold its lock, and the controller a check name and a
  state for each: a change of the protocol between them
  (`internal/agent`), which is the owner's to ask for.  `boot.Runs` makes
  a `Runner` of a `Machine` already, so `boardexec` would take one.
- **Userland and scripts beyond the board.**  `-userland` boots QEMU on the
  root and judges by the prompt; the board's agent also serves the root
  over 9P and runs a hook that prints `BVF-LAB-TESTS-PASS`.  A script
  (`-bench`) therefore only runs on the board, and the ET-SoC-1 boots
  from a RAM disk and takes no root.  The checks of `etsoc1`'s profile
  need the program: `boot.Drive` can give any style that has an
  `Input` to a test that types, but `nixy boot` only judges by markers.
- **Stanzas of `uboot` share nothing.**  Each is a whole board: its own
  staging account, ssh key, known hosts, power unit and serial port.  Two
  boards on one host want two units of `bvf-power@.service` and two
  accounts.  Nothing checks that two stanzas, or a stanza and the file's
  board, are not one board: only the locks keep them apart, and the lock
  of each is its own unless the stanza names one that it shares (the
  serial port of a board is not opened exclusively).
- **`-list` does not look inside the stanzas.**  The shape is checked
  when the file is read and the keys when the target is found, so a typo
  shows when the target is booted, not when it is listed.
- **A boot that keeps images on the machine.**  Every boot stages the
  firmware and kernel again.  Keeping them where the machine can find them
  (by sha256, so that a boot of the same images is only a start) would go
  between `Prepare` and `Start`, for the styles that have a place to keep
  them; it was not built, since the board's side (`setup/board`) would
  need a verb to keep and to find an image, and nothing has asked for it
  yet.
- **No workflow runs the tests of `nixy boot` in QEMU.**  `TestBootTarget`
  and `TestBootTargetFromTheConfiguration` need `-roots`, as `TestSmoke`
  does, and the step of the 9rva23 job that runs every other test has no
  roots: there they are skipped, strict or not, so that the step does not
  fail.  They run where somebody runs `go test ./qtest -roots DIR`.  In CI
  they would be a step of the smoke job, which has the roots, with
  `-run '^TestBootTarget'`: a change of `smoke.yml`, which is the owner's.

### The CI keeps a shell launcher and `build.sh`

The smoke tests and the kernel tests are Go tests (`service/qtest`), run by
`smoke.yml`.  What stays in `.github/ci` is shell:

- `qemu`, the launcher a developer runs, with VGA, kitty, the emulator and
  `-x`.  `qemu.Boot` makes the command that the CI needs and `TestLauncher`
  fails if the two differ, but only for what the CI uses; a Go launcher with
  every option would be what phase 2 deleted.
- `build.sh`, which boots the amd64 build guest with the launcher and waits
  under `expect` for `BATCH-PASS`; `kernel.yml` installs `expect` for it.  It
  could start `qemu.Boot` and wait as `TestSmoke` does.  It is a build, not
  a test, and has no false green, so it was not done.
- No workflow runs `go vet ./... && go test ./...` in `service`, so
  `TestLauncher`, which holds `Boot` to the launcher, and the rest of the
  module's tests run where somebody runs them.  The CI runs only
  `go test ./qtest`.  A workflow for the module is small.

## Found, not fixed

- `kernel.yml` uploads the complete root of 386, amd64, arm64 and riscv64
  (`root-ARCH-<sha>`): 130, 128, 164 and 223 MB, 645 MB for each run, kept 14
  days, for the smoke tests and the lab.  The nine `9front-ARCH-<sha>`
  artifacts, which the release job takes, are another 718 MB, so a run stores
  1.36 GB (sizes of the first run on GitHub, 49191210230).  Each root holds
  the whole checkout and the architecture's binaries, so a run stores the
  checkout four times.  If storage matters, `retention-days` is the knob: the
  smoke tests download the roots in the same run, and the controller
  downloads a job's artifact once and keeps it until the job is over.
- A build that stops making progress is not stopped, and it happens.  In run
  49222054640 (`nixy` at 298fd02ae) seven builds finished in 351 to 443 s,
  while `build (arm)` and `build (riscv64)` were still in the step `Build ARCH
  userland and kernels` after 49 minutes.  `smoke` and `release` need all nine
  builds, so they never started, and the run ends when the job's limit does,
  `timeout-minutes: 180` in `kernel.yml`, three hours after it started.  Two
  of the 27 builds seen on GitHub hung (7%), which would put a hung build in
  about half of the runs of nine; two is a small sample.  A local build of
  `108ca1dbb`, which does not have the three kernel fixes, went quiet in the
  same way: the riscv64 kernels, after `mnt: unexpected reply from #9/0 tag
  14`, printed by the guest while it made the boot file system; it was
  killed after 15 minutes, and the second try took 3 min 26 s.  The guest is
  the amd64 bootstrap of the latest release, so the series' sources are
  compiled in it and not run, and the fixes are not the cause.  The `expect`
  of `build.sh` has no timeout, and the builds on GitHub take 5 to 11 minutes
  (386, the longest, 630 s).  A limit of 45 minutes on the job is four times
  the longest build, and bounds the loss; a watchdog in `build.sh` (a timeout
  on the `expect`, kill the guest, try once more) would make a hang cost
  minutes, and the run would finish.
- A GitHub failure at report time loses the verdict.  `finish` in
  `internal/controller/runner.go` saves the job as done and then
  reports to GitHub; if that fails, the `unreported` event is logged and
  the check run stays in progress.  The report should be saved, and
  retried until it is made.  The scenario `unreported` of `LIFECYCLE.md`
  shows it.
- `nixy 9p` refuses to create append-only and exclusive-use files.
  Glenda's profile runs `webcookies`, which wants the lock file
  `L.webcookies`, an exclusive-use file, so it prints "cannot acquire jar
  lock" and the profile carries on; nothing the lab tests needs it.
  Keeping the two bits would need somewhere on the Linux file system to
  put them.
- A job's root, 223 MB for riscv64, is held in memory whole: twice on the
  controller (read from its file, then copied into the submission), and
  on the agent while `nixy remote` reads the submission, before it is
  written to the spool.  Fine for one job at a time on a host with half
  a GB to spare.  To stream it, the controller reads the file
  once to get the sum, which goes ahead of the data on the command line,
  and again to send it; the agent writes the stream to the spool as it
  arrives and unpacks the kernel from there.

- A GitHub error at the start of a job is retried without bound.  `Execute`
  (`internal/controller/execute.go`, near line 28) returns on an error from
  the run lookup or from creating the first check run before it counts a
  try, so a permanent 4xx on one job is tried again at every poll interval,
  and as that job is the head of the queue, the queue waits behind it.
  Counting the try first, or telling a permanent GitHub error from a
  transient one, is a few lines.
- The agent writes into the pull request's tree without confinement.
  `TarRoots.Prepare` (`internal/agent`) unpacks the root with GNU tar and
  then writes `rc/bin`, the test script and `termrc.local` with plain `os`
  calls, so a root whose `rc` or `rc/bin` is a symlink makes the agent write
  wherever `bvflab` can.  The unit's sandbox (`ProtectSystem=strict`,
  `StateDirectory`) bounds that to the lab's state.  The fix is to open those
  paths under an `os.Root`, as `nixy 9p` does to serve the tree.
- A root that does not unpack is a lab problem.  It is retried once and
  followed by a recovery, a power cycle of the board, where it should be the
  build's failure: no retry, no cycle, and one line on the check run.
- Cancelling a job does not reach the staging.  `stage.SSH.Stage` and `Clear`
  (`internal/stage`) run their ssh with `context.Background()`, so a job that
  is cancelled while its files are being copied waits for the copy.
- Small things, each a few lines: "No riscv64 build" is hard-coded in
  `artifact.go`, in a controller that is meant to know no board; the
  executor's doc comment and the traces of `LIFECYCLE.md` still name the old
  artifact `9front-riscv64-<sha>`, which the CI replaced with
  `root-riscv64-<sha>`; the comment of the `executor` package says that
  `Recover` runs after every restart, and the code runs it only if a job was
  running; the retry path updates the check run before it saves, the opposite
  of `finish`; and `etsoc1` does not keep two runs apart (both write
  `etsoc1.out/`) and leaves the cores out of reset after a boot that failed.

## Carried until `et` has them

The CI builds `et`'s own kernels, and three of the 45 tests of `qtest` check
fixes that `et` does not have yet: `TestForkWake`, `TestRegs` and
`TestMaxionCPUWait` fail on a root built from `et`, and with them the "QEMU
tests" step of the 9rva23 smoke job (it failed in the first run on GitHub, at
`108ca1dbb`; the same build, packed and run on one host, fails those three
and passes the other 42).  The branch carries the fixes as three commits,
cherry-picked with their authors and dates from the branches that hold them,
without the test fragments those branches add, since the tests are Go tests
now:

- `rva23: wake the hart a readied process waits for`, from `idlewake`: a
  process readied for an idle hart waits for the hart's next clock tick, and
  four copies of a fork loop, each wired to its own hart, take about a
  hundred times as long as one (`TestForkWake`);
- `9/rva23: keep the kernel's csrs in setregisters`, from
  `rva23-setregisters`: `noted` and writes to `/proc/n/regs` let the user
  choose `status`, so a process that sets SPP returns from the kernel in
  supervisor mode, at its own pc (`TestRegs`);
- `maxion: bake the CI's nvram into maxioncpuwait`, from `pr4-min`: the
  Maxion has no disk for an nvram, so `factotum` asks for its keys on the
  console and `cpuwait` does not listen until someone types them
  (`TestMaxionCPUWait`).

`port/proc.c` is shared by every architecture, so the branch was also built
for amd64, where `9pc64` and `9pc64cpuwait` pass their smoke tests.  When
`et` takes the fixes, a rebase drops the three commits.  When the base moves
and one of those three tests fails, look here first.

## Waiting on the owner

Not code, or code that is waiting for a decision:

- **Whether `et` takes the three fixes.**  They are the owner's branches
  (`idlewake`, `rva23-setregisters`, `pr4-min`), and `rvs/9front`'s `nixy` has
  them.  Until `et` has them, a pull request of this series against `et`
  carries them, or its 9rva23 job fails.  One of the three, `rva23: wake the
  hart a readied process waits for`, changes `port/proc.c`, which every
  architecture builds, so the other maintainers of `et` may want to see it
  first.  After `et` takes them, a rebase drops the three commits (see the
  section above).
- **A time limit for the build job in `kernel.yml`, or a watchdog in
  `build.sh`.**  The limit is `timeout-minutes: 180` now, and the builds on
  GitHub take 5.5 to 10.5 minutes; `timeout-minutes: 45` would stop a hung
  build after four times the longest one (see the build that hangs, above;
  run 49222054640 had two).  The watchdog is better, since a stopped build
  still fails the run: it is a timeout on the `expect` of `build.sh`, which
  kills the guest and starts it again once.  Both are CI files, which the
  owner reviews, so neither was changed.
- **A window for a job with userland on the real BeagleV-Fire.**  What this
  series changed on that path (the CI's packing of the root, the agent's
  unpacking, `nixy 9p` instead of the old 9P server, the rename to `nixy`)
  has run against fake boards and a fake root only.  A job by hand through
  the agent, with the root of a CI run or the fake one, is the test left.

## Planned

Chosen by the owner, not started.  The sizes are estimates of production
lines, from reading the code:

- A derived job id, and the end of the "may still be running" ladder: the
  latches, the quarantine, the owner lease, the tombstones and the
  `Clone`/`Restore` of the state.  The board has a single owner, and a job
  left staged that runs once more is fine, since U-Boot deletes `ci.scr`
  before it runs it.  About 800 lines fewer.
- A synchronous agent: one ssh session is one job, so `nixy remote` takes the
  board's lock, runs the job and prints the verdict, with no spool and no
  loop in the daemon.  The `tailcat` link is reliable enough for it.  Another
  500 to 650 lines fewer beyond the item before, and it needs a real job on
  the board, in a window the owner chooses.
- A smaller GitHub client that keeps every feature the controller has: about
  1,000 lines fewer.
