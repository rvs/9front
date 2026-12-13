#!/bin/sh
# One-time board setup: put hook.cmd in front of the stock boot.scr.
# Run on the board as root with hook.cmd and stock.cmd beside it;
# stock.cmd is the text of the stock boot.scr.
# Keeps boot.scr.stock for undo: cp boot.scr.stock boot.scr
set -eu
cd "$(dirname "$0")"
fw=/boot/firmware
want=c6e284d04ab33e8aed2a924d7efddf47a26165554e6980300bde6bb118f03890
sum() { sha256sum <"$1" | cut -d' ' -f1; }
if [ ! -e $fw/boot.scr.stock ]; then
	[ "$(sum $fw/boot.scr)" = "$want" ] || { echo "boot.scr is not the stock one" >&2; exit 1; }
	cp $fw/boot.scr $fw/boot.scr.stock
fi
[ "$(sum $fw/boot.scr.stock)" = "$want" ] || { echo "boot.scr.stock is not the stock one" >&2; exit 1; }
# the text follows a 64-byte header and an 8-byte length table
tail -c +73 $fw/boot.scr.stock | cmp - stock.cmd
cat hook.cmd stock.cmd >boot.cmd
mkimage -A riscv -O linux -T script -C none -n 'nixy hook' -d boot.cmd boot.scr.new
cp boot.scr.new $fw/boot.scr.tmp
sync
mv $fw/boot.scr.tmp $fw/boot.scr
sync
echo installed
