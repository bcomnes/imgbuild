#!/bin/sh
# Runs inside the Alpine Linux ARM64 chroot.
set -eu
set -x

hostname="${HOSTNAME:-alpine-arm64}"
username="${USERNAME:-admin}"
ssh_keys_url="${SSH_KEYS_URL:-}"

# Enable the community repository for sudo.
if [ -f /etc/apk/repositories ]; then
  sed -i 's|^#\(https\?://.*/community\)$|\1|' /etc/apk/repositories
fi

apk update
apk upgrade --no-cache
apk add --no-cache curl openssh sudo

echo "${hostname}" > /etc/hostname
rc-update add sshd default || true

if ! id -u "${username}" >/dev/null 2>&1; then
  adduser -D "${username}"
fi
addgroup "${username}" wheel || true

mkdir -p /etc/sudoers.d
echo '%wheel ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/wheel
chmod 440 /etc/sudoers.d/wheel

if [ -n "${ssh_keys_url}" ]; then
  sed -i 's/#PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
  sed -i 's/^PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
  mkdir -p "/home/${username}/.ssh"
  curl -fsSL "${ssh_keys_url}" > "/home/${username}/.ssh/authorized_keys"
  chown -R "${username}:${username}" "/home/${username}/.ssh"
  chmod go-w "/home/${username}"
  chmod 700 "/home/${username}/.ssh"
  chmod 600 "/home/${username}/.ssh/authorized_keys"
fi
