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
enable_resizerootfs="${ENABLE_RESIZEROOTFS:-true}"
enable_mac_host="${ENABLE_MAC_HOST:-true}"

# Enable the Alpine community repository so packages like sudo and shadow are available.
if [ -f /etc/apk/repositories ]; then
  sed -i 's|^#\(https\?://.*/community\)$|\1|' /etc/apk/repositories
fi

# Upgrade base packages and install preferred tools.
apk update
apk upgrade --no-cache
apk add --no-cache \
  avahi \
  bash \
  chrony \
  curl \
  dbus \
  doas \
  e2fsprogs-extra \
  etckeeper \
  git \
  htop \
  lsblk \
  openssh \
  parted \
  sfdisk \
  shadow \
  sudo \
  vim

# Localization.
mkdir -p /etc/profile.d
cat >/etc/profile.d/locale.sh <<EOF
export LANG=en_US.UTF-8
export LC_ALL=en_US.UTF-8
EOF

# Initialize etckeeper for /etc tracking.
export HOME=/root
git config --global user.email "${git_user_email}"
git config --global user.name "${git_user_name}"

if [ ! -d /etc/.git ]; then
  etckeeper init
  cd /etc
  git add -A
  git commit -m 'initial commit'
fi

if [ ! -x /etc/periodic/daily/etckeeper ]; then
  mkdir -p /etc/periodic/daily
  cat >/etc/periodic/daily/etckeeper <<'EOF'
#!/bin/sh
if [ -x /usr/bin/etckeeper ] && [ -d /etc/.git ]; then
  /usr/bin/etckeeper commit "daily autocommit" >/dev/null 2>&1 || true
fi
EOF
  chmod +x /etc/periodic/daily/etckeeper
fi

# Enable first-boot resize and MAC-suffix hostname OpenRC services.
if [ "$enable_resizerootfs" = "true" ]; then
  rc-update add resizerootfs default || true
fi
if [ "$enable_mac_host" = "true" ]; then
  rc-update add mac-host default || true
fi

# Set hostname.
echo "${hostname}" > /etc/hostname

# Enable SSH, NTP, and Avahi mDNS on boot.
rc-update add sshd default || true
rc-update add chronyd default || true
rc-update add dbus default || true
rc-update add avahi-daemon default || true

# Disable SSH password authentication.
sed -i 's/#PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config
sed -i 's/^PasswordAuthentication yes/PasswordAuthentication no/g' /etc/ssh/sshd_config

# Create user and add to wheel and video groups.
if ! id -u "${username}" >/dev/null 2>&1; then
  adduser -D -s /bin/bash "${username}"
fi
addgroup "${username}" wheel || true
addgroup "${username}" video || true

if [ "$lockdown_root" = "true" ]; then
  if id -u alpine >/dev/null 2>&1; then
    deluser --remove-home alpine || userdel -r alpine || true
  fi
  passwd -l root
else
  if id -u alpine >/dev/null 2>&1; then
    addgroup alpine wheel || true
  fi
fi

# Set up no-password sudo and doas for wheel.
mkdir -p /etc/sudoers.d /etc/doas.d
echo '%wheel ALL=(ALL) NOPASSWD: ALL' > /etc/sudoers.d/wheel
chmod 440 /etc/sudoers.d/wheel
echo 'permit nopass :wheel' > /etc/doas.d/wheel.conf

# Install GitHub SSH authorized keys.
mkdir -p "/home/${username}/.ssh"
curl -fsSL "${github_keys}" > "/home/${username}/.ssh/authorized_keys"
chown -R "${username}:${username}" "/home/${username}/.ssh"
chmod go-w "/home/${username}"
chmod 700 "/home/${username}/.ssh"
chmod 600 "/home/${username}/.ssh/authorized_keys"

# Configure global git identity for the user.
su - "${username}" -c "git config --global user.name '${git_user_name}' && git config --global user.email '${git_user_email}'" || true
