#!/bin/sh
# Runs inside the Alpine Linux ARM64 chroot.
set -eu
set -x

hostname="${HOSTNAME}"
username="${USERNAME}"
github_keys="${GITHUB_KEYS}"
git_user_name="${GIT_USER_NAME}"
git_user_email="${GIT_USER_EMAIL}"
lockdown_root="${LOCKDOWN_ROOT:-true}"

# Upgrade base packages and install preferred tools.
apk update
apk upgrade --no-cache
apk add --no-cache \
  avahi \
  curl \
  dbus \
  doas \
  git \
  htop \
  openssh \
  parted \
  shadow \
  sudo \
  vim

# Set hostname.
echo "${hostname}" > /etc/hostname

# Enable SSH and Avahi mDNS on boot.
rc-update add sshd default || true
rc-update add dbus default || true
rc-update add avahi-daemon default || true

# Disable SSH password authentication.
sed -i 's/#PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
sed -i 's/^PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config

# Create user with no-password sudo/doas and GitHub SSH keys.
if ! id -u "${username}" >/dev/null 2>&1; then
  adduser -D "${username}"
fi
addgroup "${username}" wheel || true

mkdir -p /etc/sudoers.d /etc/doas.d
echo '%wheel ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/wheel
chmod 440 /etc/sudoers.d/wheel
echo 'permit nopass :wheel' > /etc/doas.d/wheel.conf

mkdir -p "/home/${username}/.ssh"
curl -fsSL "${github_keys}" > "/home/${username}/.ssh/authorized_keys"
chown -R "${username}:${username}" "/home/${username}/.ssh"
chmod go-w "/home/${username}"
chmod 700 "/home/${username}/.ssh"
chmod 600 "/home/${username}/.ssh/authorized_keys"

# Configure global git identity for the user.
su - "${username}" -c "git config --global user.name '${git_user_name}' && git config --global user.email '${git_user_email}'" || true

if [ "$lockdown_root" = "true" ]; then
  passwd -l root
fi
