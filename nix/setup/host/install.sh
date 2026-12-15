#!/bin/sh
# Host setup for the nixy agent on aifoundry1, next to the board.
# Run as root from this directory with the controller's public key:
#	sh install.sh 'ssh-ed25519 AAAA... nixy-controller'
# Idempotent.
set -eu
cd "$(dirname "$0")"
ctlkey=${1:?usage: install.sh controller-public-key}
case "$ctlkey" in
ssh-ed25519\ *) ;;
*) echo "install.sh: not an ed25519 public key" >&2; exit 1 ;;
esac

# service user; dialout for the UART; a shell for the forced command
getent group nixy >/dev/null || groupadd --system nixy
getent passwd nixy >/dev/null || useradd --system --gid nixy --groups dialout \
	--home-dir /var/lib/nixy --no-create-home --shell /bin/sh nixy
usermod --shell /bin/sh nixy
install -d -o root -g nixy -m 0750 /etc/nixy
install -d -o nixy -g nixy -m 0750 /var/lib/nixy

# key for the board's staging account
if [ ! -e /etc/nixy/board_ed25519 ]; then
	ssh-keygen -q -t ed25519 -N '' -C nixy -f /etc/nixy/board_ed25519
fi
chgrp nixy /etc/nixy/board_ed25519
chmod 0640 /etc/nixy/board_ed25519

# plug control: root-owned units that nixy may start via polkit
install -m 0755 bvf-power /usr/local/sbin/bvf-power
install -m 0644 bvf-power@.service /etc/systemd/system/bvf-power@.service
install -m 0644 50-nixy.rules /etc/polkit-1/rules.d/50-nixy.rules

# the controller's key may only run "nixy remote"
echo "restrict,command=\"/usr/local/bin/nixy remote\" $ctlkey" >/etc/nixy/controller_authorized_keys
chmod 0644 /etc/nixy/controller_authorized_keys
install -m 0644 50-nixy.conf /etc/ssh/sshd_config.d/50-nixy.conf
sshd -t
systemctl reload ssh

# nixy 9p serves each userland job's root to the board; it replaced
# u9fs, which earlier versions built and installed
systemctl disable --now bvf-lab-u9fs.socket 2>/dev/null || true
systemctl reset-failed 'bvf-lab-u9fs@*' 2>/dev/null || true
rm -f /etc/systemd/system/bvf-lab-u9fs.socket /etc/systemd/system/bvf-lab-u9fs@.service /usr/local/bin/u9fs
install -d -o nixy -g nixy -m 0755 /var/lib/nixy/userland /var/lib/nixy/userland/roots
install -m 0644 nixy-9p.socket /etc/systemd/system/nixy-9p.socket
install -m 0644 nixy-9p.service /etc/systemd/system/nixy-9p.service

# the agent; it reads /etc/nixy/labs.json, the lab's own to write (see
# "Configuration" in nix/README.md): its target is the board.
rm -f /etc/systemd/system/bvf-lab.service /etc/nixy/config.example.json
[ -e /etc/nixy/labs.json ] ||
	echo "install.sh: write /etc/nixy/labs.json before starting nixy-agent" >&2
[ ! -e /etc/nixy/config.json ] ||
	echo "install.sh: /etc/nixy/config.json is no longer read: move it into /etc/nixy/labs.json" >&2
install -m 0644 nixy-agent.service /etc/systemd/system/nixy-agent.service
systemctl daemon-reload
systemctl enable --now nixy-9p.socket
systemctl try-restart nixy-9p.service
systemctl enable nixy-agent
systemctl restart nixy-agent
echo "host setup done"
