#!/usr/bin/env bash
# Runs inside the Arch Linux ARM Raspberry Pi 5 chroot.
set -euo pipefail
set -x

hostname="${HOSTNAME}"
username="${USERNAME}"
github_keys="${GITHUB_KEYS}"
git_user_name="${GIT_USER_NAME}"
git_user_email="${GIT_USER_EMAIL}"
pi5_bootloader="${PI5_BOOTLOADER:-true}"
cm5_usb="${CM5_USB:-false}"
lockdown_root="${LOCKDOWN_ROOT:-true}"

set +u
source /etc/profile
set -u

# Initialize pacman keyring and upgrade base system.
pacman-key --init
pacman-key --populate archlinuxarm
pacman -Syyu --noconfirm --needed --disable-sandbox
gpgconf --kill all

# Switch to Raspberry Pi 5 16k kernel and official RPi firmware/bootloader.
if [ "$pi5_bootloader" = "true" ]; then
  pacman -R linux-aarch64 uboot-raspberrypi --noconfirm
  pacman -S linux-rpi-16k raspberrypi-bootloader firmware-raspberrypi raspberrypi-utils --noconfirm --needed --disable-sandbox
fi

# Localization.
sed -i 's/#en_US.UTF-8 UTF-8/en_US.UTF-8 UTF-8/g' /etc/locale.gen
locale-gen
cat >/etc/locale.conf <<EOF
LANG=en_US.UTF-8
LC_ALL=en_US.UTF-8
EOF

# Install utilities and initialize etckeeper.
pacman -S git etckeeper glibc vim htop parted sudo --noconfirm --needed --disable-sandbox

echo "${hostname}" > /etc/hostname

export HOME=/root
git config --global user.email "${git_user_email}"
git config --global user.name "${git_user_name}"

if [ ! -d /etc/.git ]; then
  etckeeper init
  cd /etc
  git add -A
  git commit -m 'initial commit'
fi
systemctl enable etckeeper.timer

# Enable first-boot resize and MAC-suffix hostname services.
systemctl enable resizerootfs.service
systemctl enable mac-host.service

# Ensure Ethernet DHCP network profile exists.
if [ ! -f /etc/systemd/network/en.network ]; then
  cat >/etc/systemd/network/en.network <<EOF
[Match]
Name=en*

[Network]
DHCP=yes
DNSSEC=no
EOF
fi

# Enable systemd-resolved with mDNS.
mkdir -p /etc/systemd/resolved.conf.d /etc/systemd/network/en.network.d
cat >/etc/systemd/resolved.conf.d/mdns.conf <<EOF
[Resolve]
MulticastDNS=yes
EOF
cat >/etc/systemd/network/en.network.d/mdns.conf <<EOF
[Network]
MulticastDNS=yes
EOF
systemctl enable systemd-resolved.service

# Harden SSH and enable pacman color.
sed -i 's/#PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
sed -i 's/#Color/Color/g' /etc/pacman.conf

# Create user and configure sudo + SSH authorized_keys.
useradd -m "${username}"
usermod -aG wheel,video "${username}"

if [ "$lockdown_root" = "true" ]; then
  userdel -r alarm
  passwd -l root
else
  usermod -aG wheel alarm
fi

mv /tmp/throttle.sh "/home/${username}/throttle.sh"
chown "${username}:${username}" "/home/${username}/throttle.sh"
chmod +x "/home/${username}/throttle.sh"

mkdir -p "/home/${username}/.ssh"
curl -fsSL "${github_keys}" > "/home/${username}/.ssh/authorized_keys"
chown -R "${username}:${username}" "/home/${username}/.ssh"
chmod go-w "/home/${username}"
chmod 700 "/home/${username}/.ssh"
chmod 600 "/home/${username}/.ssh/authorized_keys"

echo '%wheel ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/wheel
chmod 440 /etc/sudoers.d/wheel

# Optional Compute Module 5 USB host mode overlay.
if [ "$cm5_usb" = "true" ]; then
  printf '\n[cm5]\ndtoverlay=dwc2,dr_mode=host\n' >> /boot/config.txt
fi
