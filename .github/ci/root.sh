#!/bin/sh
# root.sh ARCH, run from the top of the checkout after build.sh.
# Packs ARCH's complete root as root-ARCH.tar.gz: the commit's files with
# ARCH.tar.gz unpacked over them, the root that the smoke tests (nix/service,
# qtest) boot, in one file.
# The checkout itself is no root any more: build.sh has changed it.
set -e

d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
chmod 755 "$d"
git archive HEAD | tar -x -C "$d"
tar -x -f "$1.tar.gz" -C "$d"
tar -c -z -f "root-$1.tar.gz" -C "$d" --owner=0 --group=0 --numeric-owner .
