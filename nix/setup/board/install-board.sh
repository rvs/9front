#!/bin/sh
# One-time board setup for nixy.  Run on the board as root, from a
# directory holding these files and lab.pub, the lab's public key,
# with the board's fixed address on the lab's network:
#	sh install-board.sh 192.168.7.2/24
# Idempotent.
set -eu
cd "$(dirname "$0")"
addr=${1:?usage: install-board.sh address/prefix}
echo "$addr" | grep -Eqx '[0-9]{1,3}(\.[0-9]{1,3}){3}/[0-9]{1,2}' ||
	{ echo "install-board.sh: $addr is not an IPv4 address/prefix" >&2; exit 1; }
test -s lab.pub

# staging account: key-only, forced command, no shell
getent passwd nixy >/dev/null ||
	useradd --system --create-home --home-dir /var/lib/nixy --shell /bin/sh nixy
passwd -l nixy >/dev/null
install -m 0755 bvf-stage bvf-stage-ssh /usr/local/sbin/
install -m 0440 nixy.sudoers /etc/sudoers.d/nixy
visudo -cf /etc/sudoers.d/nixy
install -d -o nixy -g nixy -m 0700 /var/lib/nixy/.ssh
printf 'restrict,command="/usr/local/sbin/bvf-stage-ssh" %s\n' "$(cat lab.pub)" >/var/lib/nixy/.ssh/authorized_keys
chown nixy:nixy /var/lib/nixy/.ssh/authorized_keys
chmod 0600 /var/lib/nixy/.ssh/authorized_keys

# device tree for test kernels: Linux's, as U-Boot and HSS left it
mkdir -p /boot/firmware/bvf
cp /sys/firmware/fdt /boot/firmware/bvf/board.dtb
sync

# fixed address beside DHCP; eth0.network stays, this sorts first
sed "s|@ADDRESS@|$addr|" 10-nixy.network >/etc/systemd/network/10-nixy.network
chmod 0644 /etc/systemd/network/10-nixy.network
networkctl reload

./install-hook.sh
echo board setup done
