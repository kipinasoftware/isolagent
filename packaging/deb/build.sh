#!/bin/sh
# Builds a .deb from a Linux release tree (make release): the tree goes to
# /usr/lib/isolagent, and /usr/bin/isolagent links to its binary, which finds
# the kernel and initrd next to itself through the link.
#
# usage: packaging/deb/build.sh <release dir> <version>   (version without the v)
set -eu

dist=$1
version=$2
out=$dist.deb
pkg=$(mktemp -d)
trap 'rm -rf "$pkg"' EXIT

mkdir -p "$pkg/DEBIAN" "$pkg/usr/lib" "$pkg/usr/bin"
cp -R "$dist" "$pkg/usr/lib/isolagent"
ln -s ../lib/isolagent/bin/isolagent "$pkg/usr/bin/isolagent"

# dpkg reads the last hyphen as the Debian revision: git describe's 1.8.0-3-gabc becomes 1.8.0+3+gabc.
cat > "$pkg/DEBIAN/control" <<EOF
Package: isolagent
Version: $(printf '%s' "$version" | tr - +)
Architecture: amd64
Maintainer: Kipinä Software Oy <security@kipina.fi>
Homepage: https://github.com/kipinasoftware/isolagent
Depends: virtiofsd, uidmap
Recommends: libsecret-tools
Description: coding agents in microVMs behind an egress allowlist
 isolagent runs Claude Code, opencode or the Cursor CLI in a KVM microVM with
 no network card. The only way out is an egress gate on the host that allows
 listed domains and logs every request; credentials stay on the host.
 .
 Needs Cloud Hypervisor, which isn't packaged: run
 /usr/lib/isolagent/scripts/install-deps.sh, or install its static binary.
EOF

dpkg-deb --root-owner-group --build "$pkg" "$out"
echo "$out"
