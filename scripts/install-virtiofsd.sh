#!/bin/sh
# Installs virtiofsd (and, on Debian/Ubuntu, uidmap, which it needs for its
# sandbox) with the distribution's package manager, unless already present.
#
# Read-only shares need virtiofsd 1.11 or later (--readonly). When the one we
# end up with is older (Ubuntu 24.04 ships 1.10), virtiofsd's own static
# release is downloaded into BINDIR (default ~/.local/bin), where isolagent
# looks before the distribution's paths.
#
# Where AppArmor restricts unprivileged user namespaces (Ubuntu 24.04+),
# virtiofsd can't enter its sandbox without a profile allowing them, like the
# one Ubuntu's package ships for /usr/libexec/virtiofsd. There the binary goes
# to /usr/local/bin instead, with such a profile: only root can replace it. A
# profile on a binary the user can write would let any process of theirs swap
# it and get unrestricted user namespaces, undoing the restriction.
set -eu

# virtiofsd's static x86_64 build, attached to its GitLab release.
static_version=v1.14.0
static_url=https://gitlab.com/-/project/21523468/uploads/f505704014ae7a816e515f2a05a93d8b/virtiofsd-$static_version.zip
static_sha256=2e4fe9571f492b00baa34bc4e708e950039c5da05b830b31a8d179cb6ac8978e
static_member=target/x86_64-unknown-linux-musl/release/virtiofsd

bindir=${BINDIR:-$HOME/.local/bin}
# Where userns is restricted: root-owned, and on PATH, so isolagent finds it.
system_bindir=/usr/local/bin

sudo=
[ "$(id -u)" -eq 0 ] || sudo=sudo

# The virtiofsd isolagent runs: the same search order as its finder.
find_virtiofsd() {
	if [ -n "${ISOLAGENT_VIRTIOFSD:-}" ]; then
		echo "$ISOLAGENT_VIRTIOFSD"
		return
	fi
	command -v virtiofsd 2>/dev/null && return
	for p in "$HOME/.local/bin/virtiofsd" /usr/lib/virtiofsd /usr/libexec/virtiofsd; do
		if [ -x "$p" ]; then
			echo "$p"
			return
		fi
	done
	return 1
}

supports_readonly() {
	"$1" --help 2>&1 | grep -q -- --readonly
}

install_package() {
	if command -v pacman >/dev/null 2>&1; then
		$sudo pacman -S --needed --noconfirm virtiofsd
	elif command -v apt-get >/dev/null 2>&1; then
		$sudo apt-get update
		# Ubuntu 22.04 and Debian 11 and 12 have no virtiofsd package: uidmap alone,
		# and the static release below. Ask for an install candidate: apt-cache show
		# succeeds for a name another package only refers to, as isolagent's .deb does.
		if LC_ALL=C apt-cache policy virtiofsd 2>/dev/null | grep -Eq 'Candidate: [^( ]'; then
			$sudo apt-get install -y virtiofsd uidmap
		else
			$sudo apt-get install -y uidmap
		fi
	elif command -v dnf >/dev/null 2>&1; then
		$sudo dnf install -y virtiofsd
	elif command -v zypper >/dev/null 2>&1; then
		$sudo zypper install -y virtiofsd
	else
		echo "virtiofsd: no known package manager; install it yourself or set ISOLAGENT_VIRTIOFSD" >&2
		exit 1
	fi
}

install_static() {
	if [ "$(uname -m)" != x86_64 ]; then
		echo "virtiofsd: no static release for $(uname -m); install virtiofsd 1.11 or later yourself and set ISOLAGENT_VIRTIOFSD" >&2
		exit 1
	fi
	for tool in curl unzip sha256sum; do
		if ! command -v "$tool" >/dev/null 2>&1; then
			echo "virtiofsd: $tool is needed to download virtiofsd $static_version (on Debian and Ubuntu: sudo apt install $tool)" >&2
			exit 1
		fi
	done
	if userns_restricted; then
		if ! command -v apparmor_parser >/dev/null 2>&1; then
			echo "virtiofsd: AppArmor restricts user namespaces, but apparmor_parser is missing: see \"Ubuntu and AppArmor\" in doc/getting-started.md" >&2
			exit 1
		fi
		dest=$system_bindir
		as=$sudo
	else
		dest=$bindir
		as=
	fi
	echo "virtiofsd: downloading the static $static_version release to $dest"
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	curl -fsSL -o "$tmp/virtiofsd.zip" "$static_url"
	echo "$static_sha256  $tmp/virtiofsd.zip" | sha256sum -c --quiet -
	unzip -q -d "$tmp" "$tmp/virtiofsd.zip" "$static_member"
	$as mkdir -p "$dest"
	$as install -m 755 "$tmp/$static_member" "$dest/virtiofsd.tmp"
	$as mv "$dest/virtiofsd.tmp" "$dest/virtiofsd"
	installed=$dest/virtiofsd
	if [ "$dest" = "$system_bindir" ]; then
		allow_userns "$installed"
	elif [ "$dest" != "$HOME/.local/bin" ]; then
		echo "note: isolagent looks for virtiofsd on PATH and in ~/.local/bin: put $dest on PATH or set ISOLAGENT_VIRTIOFSD=$dest/virtiofsd"
	fi
}

userns_restricted() {
	[ "$(cat /proc/sys/kernel/apparmor_restrict_unprivileged_userns 2>/dev/null)" = 1 ]
}

# allow_userns gives one root-owned binary an AppArmor profile that lets it
# create user namespaces. Other programs stay restricted.
allow_userns() {
	profile=/etc/apparmor.d/isolagent-virtiofsd
	echo "virtiofsd: allowing user namespaces for $1 with the AppArmor profile $profile"
	printf '%s\n' \
		'# Written by isolagent'"'"'s scripts/install-virtiofsd.sh: lets this virtiofsd' \
		'# sandbox itself in user namespaces, which Ubuntu 24.04+ restricts.' \
		'abi <abi/4.0>,' \
		'include <tunables/global>' \
		'' \
		"profile isolagent-virtiofsd $1 flags=(unconfined) {" \
		'  userns,' \
		'}' | $sudo tee "$profile" >/dev/null
	$sudo apparmor_parser -r "$profile"
}

if fsd=$(find_virtiofsd); then
	if supports_readonly "$fsd"; then
		echo "virtiofsd: already installed ($fsd)"
		exit 0
	fi
	echo "virtiofsd: $fsd is older than 1.11 (no --readonly, which read-only shares need)"
else
	install_package
	if fsd=$(find_virtiofsd) && supports_readonly "$fsd"; then
		exit 0
	fi
fi
if [ -n "${ISOLAGENT_VIRTIOFSD:-}" ]; then
	echo "virtiofsd: ISOLAGENT_VIRTIOFSD ($ISOLAGENT_VIRTIOFSD) is older than 1.11: point it at a newer one, or unset it and run this again" >&2
	exit 1
fi
# Debian and Ubuntu: the static release needs newuidmap all the same, and
# unzip to unpack it.
if command -v apt-get >/dev/null 2>&1 && { ! command -v newuidmap >/dev/null 2>&1 || ! command -v unzip >/dev/null 2>&1; }; then
	$sudo apt-get install -y uidmap unzip
fi
install_static
# Another virtiofsd earlier in the search order would still win.
if fsd=$(find_virtiofsd) && [ "$fsd" != "$installed" ]; then
	echo "warning: isolagent will find $fsd before $installed: remove it, or set ISOLAGENT_VIRTIOFSD=$installed" >&2
fi
