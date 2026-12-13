#!/bin/sh
# Host setup for the nixy agent on aifoundry1, next to the board.
# Run as root from this directory with the controller's public key:
#	sh install.sh 'ssh-ed25519 AAAA... bvf-lab-controller'
# Idempotent.
set -eu
cd "$(dirname "$0")"
ctlkey=${1:?usage: install.sh controller-public-key}
case "$ctlkey" in
ssh-ed25519\ *) ;;
*) echo "install.sh: not an ed25519 public key" >&2; exit 1 ;;
esac

# service user; dialout for the UART; a shell for the forced command
getent group bvflab >/dev/null || groupadd --system bvflab
getent passwd bvflab >/dev/null || useradd --system --gid bvflab --groups dialout \
	--home-dir /var/lib/bvf-lab --no-create-home --shell /bin/sh bvflab
usermod --shell /bin/sh bvflab
install -d -o root -g bvflab -m 0750 /etc/bvf-lab
install -d -o bvflab -g bvflab -m 0750 /var/lib/bvf-lab

# key for the board's staging account
if [ ! -e /etc/bvf-lab/board_ed25519 ]; then
	ssh-keygen -q -t ed25519 -N '' -C nixy -f /etc/bvf-lab/board_ed25519
fi
chgrp bvflab /etc/bvf-lab/board_ed25519
chmod 0640 /etc/bvf-lab/board_ed25519

# plug control: root-owned units that bvflab may start via polkit
install -m 0755 bvf-power /usr/local/sbin/bvf-power
install -m 0644 bvf-power@.service /etc/systemd/system/bvf-power@.service
install -m 0644 50-bvf-lab.rules /etc/polkit-1/rules.d/50-bvf-lab.rules

# the controller's key may only run "nixy remote"
echo "restrict,command=\"/usr/local/bin/nixy remote\" $ctlkey" >/etc/bvf-lab/controller_authorized_keys
chmod 0644 /etc/bvf-lab/controller_authorized_keys
install -m 0644 50-bvf-lab.conf /etc/ssh/sshd_config.d/50-bvf-lab.conf
sshd -t
systemctl reload ssh

# nixy 9p serves each userland job's root to the board; it replaced
# u9fs, which earlier versions built and installed
systemctl disable --now bvf-lab-u9fs.socket 2>/dev/null || true
systemctl reset-failed 'bvf-lab-u9fs@*' 2>/dev/null || true
rm -f /etc/systemd/system/bvf-lab-u9fs.socket /etc/systemd/system/bvf-lab-u9fs@.service /usr/local/bin/u9fs
install -d -o bvflab -g bvflab -m 0755 /var/lib/bvf-lab/userland /var/lib/bvf-lab/userland/roots
install -m 0644 bvf-lab-9p.socket /etc/systemd/system/bvf-lab-9p.socket
install -m 0644 bvf-lab-9p.service /etc/systemd/system/bvf-lab-9p.service

# the agent; it needs no config.json, which is the host's own to write.
# An unchanged one of an earlier version names a source of commits, a
# setting that no longer exists, and goes.
rm -f /etc/systemd/system/bvf-lab.service /etc/bvf-lab/config.example.json
if [ -e /etc/bvf-lab/config.json ] &&
    [ "$(tr -d ' \t\n' </etc/bvf-lab/config.json)" = '{"userland_source":"https://github.com/aifoundry-org/9front"}' ]; then
	rm /etc/bvf-lab/config.json
fi
install -m 0644 bvf-lab-agent.service /etc/systemd/system/bvf-lab-agent.service
systemctl daemon-reload
systemctl enable --now bvf-lab-9p.socket
systemctl try-restart bvf-lab-9p.service
systemctl enable bvf-lab-agent
systemctl restart bvf-lab-agent
echo "host setup done"
