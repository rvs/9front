# Notices

bvf-lab is original work except for the third-party code listed here.

## service/internal/qemutest: from 9front's CI

- The package runs 9front's own `.github/ci/qemutest.sh` and
  `.github/ci/qemutest/*.t`, and the `nixy qemu` command its
  `.github/ci/qemu`: it has no copy of them.  Its console helpers
  (`helpers.go`), which the ET-SoC-1 checks reuse, are Go translations
  of commands in those fragments.
- The fragments `forkwake`, `regs` and `maxion/cpuwait`, which the
  `et` checkout lacked, come from the lab's former Go tests.  Those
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
  Apache License 2.0 (SPDX header kept in the file).  bvf-lab fills in
  the memory nodes and the boot arguments.
- The checks reuse the console helpers of `service/internal/qemutest`,
  translations of commands in 9front's `.github/ci/qemutest/maxion/*.t`
  and `longline.t` (above).
