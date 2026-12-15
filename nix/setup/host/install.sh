#!/bin/sh
# Host setup for the nixy agent, on the host next to the board.  Run as
# root from this directory with the controller's public key, once
# /usr/local/bin/nixy and /etc/nixy/labs.json are in place:
#	sh install.sh 'ssh-ed25519 AAAA... nixy-controller'
# What is the lab's, the board's power units and the address that its
# root is served on, is read from labs.json.  Idempotent.
set -eu
cd "$(dirname "$0")"
ctlkey=${1:?usage: install.sh controller-public-key}
case "$ctlkey" in
ssh-ed25519\ *) ;;
*) echo "install.sh: not an ed25519 public key" >&2; exit 1 ;;
esac
cfg=/etc/nixy/labs.json
nixy="/usr/local/bin/nixy config -config $cfg"
test -s $cfg || { echo "install.sh: write $cfg first (see \"Configuration\" in nix/README.md)" >&2; exit 1; }
board=$($nixy target)
[ -n "$board" ] || { echo "install.sh: $cfg names no target, the board" >&2; exit 1; }
unit=$($nixy -target "$board" power_unit)
addr=$($nixy -target "$board" root_addr)
host=$($nixy -target "$board" board_host)
on=$(printf "$unit" on) off=$(printf "$unit" off)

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

# power: the lab's root-owned units, which nixy may start via polkit
sed "s/@POWER_ON@/$on/; s/@POWER_OFF@/$off/" 50-nixy.rules >/etc/polkit-1/rules.d/50-nixy.rules
chmod 0644 /etc/polkit-1/rules.d/50-nixy.rules
for u in "$on" "$off"; do
	systemctl cat "$u" >/dev/null 2>&1 ||
		echo "install.sh: no unit $u: install the lab's power units (see \"Power\" in nix/README.md)" >&2
done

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
# on the board's network, at root_addr; without it the agent runs no
# userland jobs and nothing is served
install -d -o nixy -g nixy -m 0755 /var/lib/nixy/userland /var/lib/nixy/userland/roots
if [ -n "$addr" ]; then
	sed "s/@ROOT_ADDR@/$addr/" nixy-9p.socket >/etc/systemd/system/nixy-9p.socket
	chmod 0644 /etc/systemd/system/nixy-9p.socket
	install -m 0644 nixy-9p.service /etc/systemd/system/nixy-9p.service
else
	systemctl disable --now nixy-9p.socket nixy-9p.service 2>/dev/null || true
	rm -f /etc/systemd/system/nixy-9p.socket /etc/systemd/system/nixy-9p.service
fi

# the agent, on the board of labs.json
rm -f /etc/systemd/system/bvf-lab.service /etc/nixy/config.example.json
[ ! -e /etc/nixy/config.json ] ||
	echo "install.sh: /etc/nixy/config.json is no longer read: move it into /etc/nixy/labs.json" >&2
install -m 0644 nixy-agent.service /etc/systemd/system/nixy-agent.service
systemctl daemon-reload
if [ -n "$addr" ]; then
	systemctl enable --now nixy-9p.socket
	systemctl try-restart nixy-9p.service
fi
systemctl enable nixy-agent
systemctl restart nixy-agent
[ -s /etc/nixy/board_known_hosts ] ||
	echo "install.sh: once the board is set up, record its host key:" \
		"ssh-keyscan -t ed25519 ${host#*@} >/etc/nixy/board_known_hosts" >&2
echo "host setup done"
