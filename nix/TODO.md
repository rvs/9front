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
  (`root-ARCH-<sha>`): 130, 128, 164 and 149 MB, 571 MB for each run, kept 14
  days, for the smoke tests and the lab.  Each root holds the whole checkout
  and the architecture's binaries, so a run stores the checkout four times.
  If storage matters, `retention-days` is the knob: the smoke tests download
  the roots in the same run, and the controller downloads a job's artifact
  once and keeps it until the job is over.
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
- A job's root, about 150 MB, is held in memory whole: twice on the
  controller (read from its file, then copied into the submission), and
  on the agent while `nixy remote` reads the submission, before it is
  written to the spool.  Fine for one job at a time on a host with a
  few hundred MB to spare.  To stream it, the controller reads the file
  once to get the sum, which goes ahead of the data on the command line,
  and again to send it; the agent writes the stream to the spool as it
  arrives and unpacks the kernel from there.
