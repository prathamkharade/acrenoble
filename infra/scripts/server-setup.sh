#!/usr/bin/env bash
# One-time hardening + Docker install for a fresh Ubuntu 24.04+/Debian 12+ VPS.
# Run as root:  curl -fsSL <raw url> | bash   — or copy and run.
# Then: log in as `deploy`, clone the repo to ~/app, create infra/.env.prod, run deploy.sh.
set -euo pipefail

DEPLOY_USER=${DEPLOY_USER:-deploy}

apt-get update
apt-get -y upgrade
apt-get -y install ca-certificates curl ufw fail2ban unattended-upgrades git zstd age rclone

# Automatic security updates
dpkg-reconfigure -f noninteractive unattended-upgrades

# Docker Engine (official repo) — no Docker Desktop on servers
install -m 0755 -d /etc/apt/keyrings
curl -fsSL https://download.docker.com/linux/$(. /etc/os-release; echo "$ID")/gpg -o /etc/apt/keyrings/docker.asc
echo "deb [arch=$(dpkg --print-architecture) signed-by=/etc/apt/keyrings/docker.asc] https://download.docker.com/linux/$(. /etc/os-release; echo "$ID") $(. /etc/os-release; echo "$VERSION_CODENAME") stable" \
  > /etc/apt/sources.list.d/docker.list
apt-get update
apt-get -y install docker-ce docker-ce-cli containerd.io docker-compose-plugin
cat >/etc/docker/daemon.json <<'JSON'
{ "log-driver": "json-file", "log-opts": { "max-size": "10m", "max-file": "3" }, "live-restore": true }
JSON
systemctl restart docker

# Deploy user (SSH key only)
id "$DEPLOY_USER" >/dev/null 2>&1 || adduser --disabled-password --gecos "" "$DEPLOY_USER"
usermod -aG docker,sudo "$DEPLOY_USER"   # sudo needs a password: set it with "passwd deploy" (SSH stays key-only)
mkdir -p /home/$DEPLOY_USER/.ssh
[ -f /root/.ssh/authorized_keys ] && cp /root/.ssh/authorized_keys /home/$DEPLOY_USER/.ssh/
chown -R $DEPLOY_USER:$DEPLOY_USER /home/$DEPLOY_USER/.ssh && chmod 700 /home/$DEPLOY_USER/.ssh

# SSH: keys only, no root login
# sshd keeps the FIRST value it reads, and sshd_config includes sshd_config.d/*.conf at the top, where images
# (cloud-init, Hostinger) often set "PasswordAuthentication yes". A 00- drop-in is read before those.
sed -i 's/^#\?PasswordAuthentication.*/PasswordAuthentication no/; s/^#\?PermitRootLogin.*/PermitRootLogin no/' /etc/ssh/sshd_config
mkdir -p /etc/ssh/sshd_config.d
printf 'PermitRootLogin no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\n' > /etc/ssh/sshd_config.d/00-hardening.conf
sshd -t
systemctl reload ssh || systemctl reload sshd
sshd -T | grep -qx 'permitrootlogin no' && sshd -T | grep -qx 'passwordauthentication no' \
  || { echo "SSH hardening did not take effect: check /etc/ssh/sshd_config.d/" >&2; exit 1; }

# Firewall: only SSH + HTTP(S). Postgres is never exposed.
# NOTE: Docker-published ports bypass ufw; compose.prod.yml only publishes 80/443.
ufw default deny incoming
ufw default allow outgoing
ufw allow OpenSSH
ufw allow 80/tcp
ufw allow 443/tcp
ufw allow 443/udp
ufw --force enable

# 2 GB swap: protects small VPSes from OOM during video encoding
if ! swapon --show | grep -q swap; then
  fallocate -l 2G /swapfile && chmod 600 /swapfile && mkswap /swapfile && swapon /swapfile
  echo '/swapfile none swap sw 0 0' >> /etc/fstab
  sysctl -w vm.swappiness=10 && echo 'vm.swappiness=10' > /etc/sysctl.d/99-swappiness.conf
fi

echo "Done. Now run: passwd $DEPLOY_USER   (the sudo password; SSH stays key-only). Next: ssh $DEPLOY_USER@<server>, git clone <repo> ~/app, create ~/app/infra/.env.prod, run infra/scripts/deploy.sh"
