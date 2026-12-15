# Notices

nixy is original work except for the third-party code listed here.

## service/qtest, service/internal/qemu, service/internal/kcheck: from 9front's CI

- The tests in `service/qtest` are Go translations of 9front's own
  `.github/ci/qemutest/*.t` fragments, with the machine settings, device
  tree edits and console scripts of each; `Machine` in
  `service/internal/qemu` is the machine of `.github/ci/qemutest.sh`
  (its device tree handling and the ELF wrapper that its Python made),
  `service/internal/expect` the console procs of
  `.github/ci/qemutest.exp`, and `TestSmoke` the job of
  `.github/ci/smoke.sh`.  The console helpers in
  `service/internal/kcheck`, which the ET-SoC-1 checks reuse, are
  translations of commands in those fragments.  Those files were in
  branch `et` of aifoundry-org/9front (at `761e2b61f`) until they were
  replaced by the Go tests, and are in its history.  `Boot` in
  `service/internal/qemu` makes the command of 9front's
  `.github/ci/qemu`, which it replaced, and `cpu.nvram` beside it is
  that directory's.
- The tests `forkwake`, `regs` and `maxion/cpuwait` have no fragment in
  `et` at `761e2b61f`: they come from the lab's former Go tests.  Those
  were translations of 9front's `.github/ci/qemutest/*.t` (branch `et`
  of aifoundry-org/9front at `ee99d634`; `longline` and `maxion/*` from
  the Maxion port's branch on top of it, at `dd101de17`): the same
  machines, device tree edits and console scripts.
- 9front is under the MIT license (`lib/legal/mit` in 9front:
  Copyright © 2021 Plan 9 Foundation, Copyright © 20XX 9front authors).

## service/internal/etsoc1: the Maxion device tree

- `service/internal/etsoc1/maxion.dts.tmpl` is the 9front RAM-root
  bring-up tree for the ET-SoC-1's Maxion, whose hardware description
  is adapted from Ainekko's ET-SoC-1 Maxion Linux/OpenSBI work in
  et-platform/device-bootloaders (`src/Maxion/opensbi`), under the
  Apache License 2.0 (SPDX header kept in the file).  nixy fills in
  the memory nodes and the boot arguments.
- The checks reuse the console helpers of `service/internal/kcheck`,
  translations of commands in 9front's `.github/ci/qemutest/maxion/*.t`
  and `longline.t` (above).
