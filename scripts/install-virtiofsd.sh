#!/bin/sh
# Installs virtiofsd (and, on Debian/Ubuntu, uidmap, which it needs for its
# sandbox) with the distribution's package manager, unless already present.
set -eu

have_virtiofsd() {
	command -v virtiofsd >/dev/null 2>&1 || [ -x /usr/lib/virtiofsd ] || [ -x /usr/libexec/virtiofsd ]
}

sudo=
[ "$(id -u)" -eq 0 ] || sudo=sudo

if have_virtiofsd; then
	echo "virtiofsd: already installed"
	exit 0
fi

if command -v pacman >/dev/null 2>&1; then
	$sudo pacman -S --needed --noconfirm virtiofsd
elif command -v apt-get >/dev/null 2>&1; then
	$sudo apt-get update
	$sudo apt-get install -y virtiofsd uidmap
elif command -v dnf >/dev/null 2>&1; then
	$sudo dnf install -y virtiofsd
elif command -v zypper >/dev/null 2>&1; then
	$sudo zypper install -y virtiofsd
else
	echo "virtiofsd: no known package manager; install it yourself or set ISOLAGENT_VIRTIOFSD" >&2
	exit 1
fi
