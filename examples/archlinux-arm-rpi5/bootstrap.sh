#!/usr/bin/env bash
# Runs inside the Arch Linux ARM Raspberry Pi 5 chroot.
set -euo pipefail
set -x

hostname="${HOSTNAME:-arch-rpi5}"
username="${USERNAME:-admin}"
ssh_keys_url="${SSH_KEYS_URL:-}"
cm5_usb="${CM5_USB:-false}"

set +u
source /etc/profile
set -u

pacman-key --init
pacman-key --populate archlinuxarm
pacman -Syyu --noconfirm --needed --disable-sandbox
gpgconf --kill all

# Switch to the Raspberry Pi 5 16k kernel and official bootloader/firmware.
pacman -R linux-aarch64 uboot-raspberrypi --noconfirm
pacman -S --noconfirm --needed --disable-sandbox \
  linux-rpi-16k \
  raspberrypi-bootloader \
  firmware-raspberrypi \
  sudo

echo "${hostname}" > /etc/hostname

if ! id -u "${username}" >/dev/null 2>&1; then
  useradd -m "${username}"
fi
usermod -aG wheel "${username}"

echo '%wheel ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/wheel
chmod 440 /etc/sudoers.d/wheel

if [ -n "${ssh_keys_url}" ]; then
  sed -i 's/#PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
  mkdir -p "/home/${username}/.ssh"
  curl -fsSL "${ssh_keys_url}" > "/home/${username}/.ssh/authorized_keys"
  chown -R "${username}:${username}" "/home/${username}/.ssh"
  chmod go-w "/home/${username}"
  chmod 700 "/home/${username}/.ssh"
  chmod 600 "/home/${username}/.ssh/authorized_keys"
fi

if [ "${cm5_usb}" = "true" ]; then
  printf '\n[cm5]\ndtoverlay=dwc2,dr_mode=host\n' >> /boot/config.txt
fi
