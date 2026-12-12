# Notices

bvf-lab is original work except for the third-party code listed here.

## service/internal/ninep: 9P server, from hugelgupf/p9

- Upstream: https://github.com/hugelgupf/p9, packages `p9` and `linux`
  (plus `internal/stat_*.go`), at commit
  `d541c71dbf46ee54b2f324bd3a4ab97858b3c380` (2026-11-18).
- Upstream's origin: gVisor's `pkg/p9`, https://github.com/google/gvisor.
- Copyright 2018 The gVisor Authors, and the hugelgupf/p9 contributors.
- License: Apache License 2.0; the full text is in
  `service/internal/ninep/LICENSE`.  The original copyright and license
  headers are kept in every copied file.

Changes from upstream (Apache-2.0 section 4(b)): files we changed say so
in a `bvf-lab:` comment, and this list summarises them.

- Package `p9` renamed `ninep`; `linux` moved to `ninep/linux`.
- Dependencies removed so that only the standard library is used:
  - `github.com/u-root/uio/ulog`: replaced by a small `Logger`
    interface (`logger.go`);
  - `github.com/hugelgupf/p9/vecnet`: vectored reads replaced by
    `io.ReadFull` over each buffer (`transport.go`);
  - `golang.org/x/sys/unix` (via `internal`): `syscall.Stat_t` instead
    (`stat_linux.go`).
- Non-Linux platform files dropped (`linux/errors_unix.go`, the
  Windows, BSD and Plan 9 stat files), and tests that need packages we
  did not copy (`templatefs`, `socketpair`, `ulogtest`).
- What only gVisor and u-root use removed: the client (`client.go`,
  `client_file.go`), the fuzzer, gVisor's extension messages
  (`Twalkgetattr`, `Tucreate`, `Tumkdir`, `Tumknod`, `Tusymlink`,
  `Tflushf`), `File.WalkGetAttr` and the `9P2000.L.Google.N` versions.
- Plain 9P2000 added, the dialect of Plan 9 and 9front kernels:
  `plan9.go` is new (the messages 9P2000.L lacks, stat records, string
  errors, `..` and partial walks, ORCLOSE, directory reads as stat
  records); `server.go` and `handlers.go` pick the message registry and
  error form by the dialect `Tversion` chose, share attach and remove
  with it, and clamp reads to the I/O unit.

## service/internal/qemutest: from 9front's CI

- The package runs 9front's own `.github/ci/qemutest.sh` and
  `.github/ci/qemutest/*.t`, and the `nix qemu` command its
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
