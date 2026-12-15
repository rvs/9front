#!/bin/sh
# Setup of the nixy controller on the trusted machine that holds the
# GitHub App's key.  Run as root from this directory:
#	sh install.sh nixy app.pem 'agent-host ssh-ed25519 AAAA...'
# The last argument is the agent host's ssh host key, as a known_hosts
# line.  What the proxy of the agent's target runs, if it has one, is
# the lab's to install.  Idempotent; prints the public key for the
# agent's install.sh.
set -eu
cd "$(dirname "$0")"
[ $# -eq 3 ] || { sed -n '2,8p' "$0" >&2; exit 2; }
bin=$1 pem=$2 hostkey=$3

if [ -e /usr/local/bin/nixy ] && ! cmp -s "$bin" /usr/local/bin/nixy; then
	echo "install.sh: /usr/local/bin/nixy already exists and differs; inspect it before replacing it" >&2
	exit 1
fi

getent group nixy >/dev/null || groupadd --system nixy
getent passwd nixy >/dev/null || useradd --system --gid nixy \
	--home-dir /var/lib/nixy --no-create-home --shell /usr/sbin/nologin nixy
install -d -o root -g nixy -m 0750 /etc/nixy
install -d -o nixy -g nixy -m 0750 /var/lib/nixy

install -m 0755 "$bin" /usr/local/bin/nixy

# the App's key, readable by the service only
install -o root -g nixy -m 0640 "$pem" /etc/nixy/app.pem

# the key for the agent's forced command, and the agent's host key
if [ ! -e /etc/nixy/agent_ed25519 ]; then
	ssh-keygen -q -t ed25519 -N '' -C nixy-controller -f /etc/nixy/agent_ed25519
fi
chgrp nixy /etc/nixy/agent_ed25519
chmod 0640 /etc/nixy/agent_ed25519
echo "$hostkey" >/etc/nixy/agent_known_hosts
chmod 0644 /etc/nixy/agent_known_hosts

# /etc/nixy/labs.json is the lab's own to write (see "Configuration" in
# nix/README.md), readable by the group nixy.
[ -e /etc/nixy/labs.json ] ||
	echo "install.sh: write /etc/nixy/labs.json (mode 0640, group nixy) before starting nixy" >&2
[ ! -e /etc/nixy/config.json ] ||
	echo "install.sh: /etc/nixy/config.json is no longer read: move it into /etc/nixy/labs.json" >&2
install -m 0644 nixy.service /etc/systemd/system/nixy.service
systemctl daemon-reload
echo "controller setup done; the agent's install.sh wants:"
cat /etc/nixy/agent_ed25519.pub
