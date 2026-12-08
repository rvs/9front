#!/bin/sh
# One-time board setup for bvf-lab.  Run on the board as root, from a
# directory holding these files and lab.pub, the lab's public key.
# Idempotent.
set -eu
cd "$(dirname "$0")"
test -s lab.pub

# staging account: key-only, forced command, no shell
getent passwd bvflab >/dev/null ||
	useradd --system --create-home --home-dir /var/lib/bvflab --shell /bin/sh bvflab
passwd -l bvflab >/dev/null
install -m 0755 bvf-stage bvf-stage-ssh /usr/local/sbin/
install -m 0440 bvf-lab.sudoers /etc/sudoers.d/bvf-lab
visudo -cf /etc/sudoers.d/bvf-lab
install -d -o bvflab -g bvflab -m 0700 /var/lib/bvflab/.ssh
printf 'restrict,command="/usr/local/sbin/bvf-stage-ssh" %s\n' "$(cat lab.pub)" >/var/lib/bvflab/.ssh/authorized_keys
chown bvflab:bvflab /var/lib/bvflab/.ssh/authorized_keys
chmod 0600 /var/lib/bvflab/.ssh/authorized_keys

# device tree for test kernels: Linux's, as U-Boot and HSS left it
mkdir -p /boot/firmware/bvf
cp /sys/firmware/fdt /boot/firmware/bvf/board.dtb
sync

# fixed address beside DHCP; eth0.network stays, this sorts first
install -m 0644 10-bvf-lab.network /etc/systemd/network/10-bvf-lab.network
networkctl reload

./install-hook.sh
echo board setup done
