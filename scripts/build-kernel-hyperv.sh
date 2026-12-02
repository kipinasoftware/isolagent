#!/bin/sh
# Builds the guest kernel for the native Windows backend (issue #12): upstream
# Linux at the Kata kernel's version, configured with the Kata config
# (kernel/kata-config-*, from the Kata release the Makefile pins) plus
# kernel/hyperv.config. Run on Linux x86_64 with the kernel build tools
# (gcc, make, flex, bison, bc, libelf-dev, libssl-dev).
#
#	scripts/build-kernel-hyperv.sh [outdir]	# default: .out/kernel-hyperv
#
# Writes <outdir>/vmlinux and <outdir>/config. Uses ccache when it's
# installed. KERNEL_BUILD_DIR (default: a temporary directory) is where the
# source is unpacked; keep it the same between builds for ccache hits.
set -eu

KERNEL_VERSION=6.18.35
KERNEL_SHA256=f78602932219125e211c5f5bfd84edcfd4ec5ce88fc944f8248413f665bef236
KATA_CONFIG=kata-config-$KERNEL_VERSION-202

repo=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-$repo/.out/kernel-hyperv}
mkdir -p "$out"
out=$(cd "$out" && pwd)
if [ -n "${KERNEL_BUILD_DIR:-}" ]; then
	src=$KERNEL_BUILD_DIR
	rm -rf "$src"
	mkdir -p "$src"
else
	src=$(mktemp -d)
	trap 'rm -rf "$src"' EXIT
fi

echo "kernel: fetching linux-$KERNEL_VERSION"
tarball=$src.tar.xz
curl -fsSL -o "$tarball" "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-$KERNEL_VERSION.tar.xz"
echo "$KERNEL_SHA256  $tarball" | sha256sum -c -
tar -xJf "$tarball" -C "$src" --strip-components 1
rm "$tarball"

cd "$src"
cp "$repo/kernel/$KATA_CONFIG" .config
scripts/kconfig/merge_config.sh -m .config "$repo/kernel/hyperv.config"
make olddefconfig

# merge_config only warns when a value doesn't stick; fail instead.
grep -E '^(CONFIG_|# CONFIG_.* is not set$)' "$repo/kernel/hyperv.config" | while read -r line; do
	grep -qx "$line" .config || { echo "kernel: $line did not stick" >&2; exit 1; }
done || exit 1

# Fixed build identity, so the version string doesn't change every build.
export KBUILD_BUILD_USER=isolagent KBUILD_BUILD_HOST=build KBUILD_BUILD_TIMESTAMP="$KERNEL_VERSION"
cc=gcc
if command -v ccache >/dev/null; then
	cc="ccache gcc"
	export CCACHE_BASEDIR="$src"
	ccache --zero-stats >/dev/null
fi
echo "kernel: building vmlinux with $(nproc) jobs, CC=$cc"
make -j"$(nproc)" CC="$cc" vmlinux
[ "$cc" = gcc ] || ccache --show-stats
cp vmlinux "$out/vmlinux"
cp .config "$out/config"
ls -l "$out"
