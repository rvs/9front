#!/bin/sh
# Setup of the nix controller on the trusted machine that holds the
# GitHub App's key.  Run as root from this directory:
#	sh install.sh bvf-lab-binary app.pem tailcat tailcat-key.json \
#		'aifoundry1 ssh-ed25519 AAAA...'
# The last argument is the agent host's ssh host key, as a known_hosts
# line.  Idempotent; prints the public key for the agent's install.sh.
set -eu
cd "$(dirname "$0")"
[ $# -eq 5 ] || { sed -n '2,7p' "$0" >&2; exit 2; }
bin=$1 pem=$2 tailcat=$3 tckey=$4 hostkey=$5

if [ -e /usr/local/bin/nix ] && ! cmp -s "$bin" /usr/local/bin/nix; then
	echo "install.sh: /usr/local/bin/nix already exists and differs; inspect it before replacing it" >&2
	exit 1
fi

getent group bvflab >/dev/null || groupadd --system bvflab
getent passwd bvflab >/dev/null || useradd --system --gid bvflab \
	--home-dir /var/lib/bvf-lab --no-create-home --shell /usr/sbin/nologin bvflab
install -d -o root -g bvflab -m 0750 /etc/bvf-lab
install -d -o bvflab -g bvflab -m 0750 /var/lib/bvf-lab

install -m 0755 "$bin" /usr/local/bin/nix
install -m 0755 "$tailcat" /usr/local/bin/tailcat
install -d -o bvflab -g bvflab -m 0700 /var/lib/bvf-lab/.config /var/lib/bvf-lab/.config/tailcat \
	/var/lib/bvf-lab/.config/tailcat/keys
install -o bvflab -g bvflab -m 0600 "$tckey" /var/lib/bvf-lab/.config/tailcat/keys/client-default.private.json

# the App's key, readable by the service only
install -o root -g bvflab -m 0640 "$pem" /etc/bvf-lab/app.pem

# the key for the agent's forced command, and the agent's host key
if [ ! -e /etc/bvf-lab/agent_ed25519 ]; then
	ssh-keygen -q -t ed25519 -N '' -C bvf-lab-controller -f /etc/bvf-lab/agent_ed25519
fi
chgrp bvflab /etc/bvf-lab/agent_ed25519
chmod 0640 /etc/bvf-lab/agent_ed25519
echo "$hostkey" >/etc/bvf-lab/agent_known_hosts
chmod 0644 /etc/bvf-lab/agent_known_hosts

[ -e /etc/bvf-lab/config.json ] || install -m 0640 -g bvflab config.example.json /etc/bvf-lab/config.json
install -m 0644 bvf-lab.service /etc/systemd/system/bvf-lab.service
systemctl daemon-reload
echo "controller setup done; the agent's install.sh wants:"
cat /etc/bvf-lab/agent_ed25519.pub
