#!/usr/bin/env bash
# Runs inside the Arch Linux x86_64 chroot.
set -euo pipefail
set -x

hostname="${HOSTNAME:-arch-x86-64}"
username="${USERNAME:-admin}"
ssh_keys_url="${SSH_KEYS_URL:-}"

set +u
source /etc/profile
set -u

pacman-key --init
pacman-key --populate archlinux
pacman -Syyu --noconfirm --needed --disable-sandbox
gpgconf --kill all

pacman -S --noconfirm --needed --disable-sandbox curl openssh sudo

echo "${hostname}" > /etc/hostname
systemctl enable sshd.service

if ! id -u "${username}" >/dev/null 2>&1; then
  useradd -m "${username}"
fi
usermod -aG wheel "${username}"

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

# Keep downloaded package archives out of the flashable image.
pacman -Scc --noconfirm
