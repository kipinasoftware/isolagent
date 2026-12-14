#!/bin/sh
# Builds an .rpm from a Linux release tree (make release), laid out like the
# .deb (packaging/deb/build.sh): the tree goes to /usr/lib/isolagent, and
# /usr/bin/isolagent links to its binary, which finds the kernel and initrd
# next to itself through the link. Needs rpmbuild (Debian/Ubuntu: rpm).
#
# usage: packaging/rpm/build.sh <release dir> <version>   (version without the v)
set -eu

dist=$(cd "$1" && pwd)
# rpm reads a hyphen as the start of the release: git describe's 1.8.0-3-gabc becomes 1.8.0+3+gabc
version=$(printf '%s' "$2" | tr - +)
top=$(mktemp -d)
trap 'rm -rf "$top"' EXIT

cat > "$top/isolagent.spec" <<SPEC
Name:          isolagent
Version:       $version
Release:       1
Summary:       Coding agents in microVMs behind an egress allowlist
License:       Apache-2.0
URL:           https://github.com/kipinasoftware/isolagent
# Static Go binaries, plus a guest kernel and initrd that must stay as built:
# no debuginfo, no stripping, no requirements read from the example scripts
%global debug_package %{nil}
%global __os_install_post %{nil}
AutoReq:       no
Requires:      /usr/bin/newuidmap
Recommends:    virtiofsd
Recommends:    libsecret

%description
isolagent runs Claude Code, Pi, opencode, the Cursor CLI or the Antigravity CLI in a
KVM microVM with no network card. The only way out is an egress gate on the host that allows
listed domains and logs every request; credentials stay on the host.

Needs Cloud Hypervisor, which isn't packaged: run
/usr/lib/isolagent/scripts/install-deps.sh, or install its static binary.
Also needs virtiofsd 1.11 or later; install-deps.sh gets one where the
distribution's is missing or older.

%install
mkdir -p %{buildroot}/usr/lib %{buildroot}/usr/bin
cp -a "$dist" %{buildroot}/usr/lib/isolagent
ln -s ../lib/isolagent/bin/isolagent %{buildroot}/usr/bin/isolagent

%files
%defattr(-,root,root,-)
/usr/lib/isolagent
/usr/bin/isolagent
SPEC

# stdout is only the .rpm's path, which the caller reads
rpmbuild --quiet --define "_topdir $top" --target x86_64 -bb "$top/isolagent.spec" >&2
out=$(dirname "$dist")/$(basename "$dist").rpm
mv "$top"/RPMS/x86_64/isolagent-*.rpm "$out"
echo "$out"
