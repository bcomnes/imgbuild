#!/usr/bin/env bash
# Runs inside the Arch Linux x86_64 chroot.
set -euo pipefail
set -x

hostname="${HOSTNAME}"
username="${USERNAME}"
github_keys="${GITHUB_KEYS}"
git_user_name="${GIT_USER_NAME}"
git_user_email="${GIT_USER_EMAIL}"
lockdown_root="${LOCKDOWN_ROOT:-true}"

set +u
source /etc/profile
set -u

# Initialize keyring if needed and upgrade packages.
pacman-key --init
pacman-key --populate archlinux
pacman -Syyu --noconfirm --needed --disable-sandbox
gpgconf --kill all

# Localization.
sed -i 's/#en_US.UTF-8 UTF-8/en_US.UTF-8 UTF-8/g' /etc/locale.gen
locale-gen
cat >/etc/locale.conf <<EOF
LANG=en_US.UTF-8
LC_ALL=en_US.UTF-8
EOF

# Install utilities and initialize etckeeper.
pacman -S git etckeeper vim htop parted sudo openssh curl --noconfirm --needed --disable-sandbox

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

# Enable systemd-resolved with mDNS and SSH.
mkdir -p /etc/systemd/resolved.conf.d
cat >/etc/systemd/resolved.conf.d/mdns.conf <<EOF
[Resolve]
MulticastDNS=yes
EOF
systemctl enable systemd-resolved.service sshd.service

# Harden SSH and enable pacman color.
sed -i 's/#PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
sed -i 's/^PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
sed -i 's/#Color/Color/g' /etc/pacman.conf

# Create user with no-password sudo and GitHub SSH keys.
if ! id -u "${username}" >/dev/null 2>&1; then
  useradd -m "${username}"
fi
usermod -aG wheel "${username}"

if [ "$lockdown_root" = "true" ]; then
  if id -u arch >/dev/null 2>&1; then
    userdel -r arch
  fi
  passwd -l root
fi

mkdir -p "/home/${username}/.ssh"
curl -fsSL "${github_keys}" > "/home/${username}/.ssh/authorized_keys"
chown -R "${username}:${username}" "/home/${username}/.ssh"
chmod go-w "/home/${username}"
chmod 700 "/home/${username}/.ssh"
chmod 600 "/home/${username}/.ssh/authorized_keys"

echo '%wheel ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/wheel
chmod 440 /etc/sudoers.d/wheel
