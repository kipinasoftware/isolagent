#!/bin/sh
# Installs what isolagent needs on a Linux host and the release tarball doesn't
# carry: Cloud Hypervisor (a static release binary, saved as cloud-hypervisor in
# BINDIR, default ~/.local/bin) and virtiofsd (from the distribution's package
# manager; asks for sudo). Both are skipped when already present.
# Used by `make deps` and shipped in the release tarball.
set -eu

version=${CLOUD_HYPERVISOR_VERSION:-v54.0}
bindir=${BINDIR:-$HOME/.local/bin}
dir=$(cd "$(dirname "$0")" && pwd)

if [ "$(uname -s)" != Linux ]; then
	echo "deps: nothing to install on $(uname -s)"
	exit 0
fi
if [ "$(uname -m)" != x86_64 ]; then
	echo "deps: only x86_64 is supported (this is $(uname -m))" >&2
	exit 1
fi

if command -v cloud-hypervisor >/dev/null 2>&1 || command -v cloud-hypervisor-static >/dev/null 2>&1 ||
	[ -n "${ISOLAGENT_CLOUD_HYPERVISOR:-}" ] || [ -x "$bindir/cloud-hypervisor" ]; then
	echo "cloud-hypervisor: already installed"
else
	echo "cloud-hypervisor: downloading $version to $bindir"
	mkdir -p "$bindir"
	curl -fsSL -o "$bindir/cloud-hypervisor.tmp" \
		"https://github.com/cloud-hypervisor/cloud-hypervisor/releases/download/$version/cloud-hypervisor-static"
	chmod +x "$bindir/cloud-hypervisor.tmp"
	mv "$bindir/cloud-hypervisor.tmp" "$bindir/cloud-hypervisor"
fi

"$dir/install-virtiofsd.sh"

case ":$PATH:" in
*":$bindir:"*) ;;
*)
	echo "note: $bindir isn't on this shell's PATH yet (Ubuntu and Debian add it at login, once it exists): run 'export PATH=\"$bindir:\$PATH\"' or log in again before running isolagent from there"
	# isolagent looks in ~/.local/bin itself, but not in another BINDIR.
	if [ -x "$bindir/cloud-hypervisor" ]; then
		if [ "$bindir" = "$HOME/.local/bin" ]; then
			echo "note: isolagent finds $bindir/cloud-hypervisor even so"
		else
			echo "note: for isolagent to find $bindir/cloud-hypervisor, put $bindir on PATH or set ISOLAGENT_CLOUD_HYPERVISOR=$bindir/cloud-hypervisor"
		fi
	fi
	;;
esac

if [ ! -r /dev/kvm ] || [ ! -w /dev/kvm ]; then
	echo "warning: no access to /dev/kvm: add yourself to the kvm group ('sudo usermod -aG kvm $USER'), then log out and in again: a shell opened before that has no access, so isolagent build and up fail until you do"
fi
