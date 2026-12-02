#!/bin/sh
# Builds the guest kernel for the native Windows backend (issue #12): upstream
# Linux at the Kata kernel's version, configured with the Kata config plus
# kernel/hyperv.config. Run on Linux x86_64 with the kernel build tools
# (gcc, make, flex, bison, bc, libelf-dev, libssl-dev) and zstd.
#
#	scripts/build-kernel-hyperv.sh [outdir]	# default: .out/kernel-hyperv
#
# Writes <outdir>/vmlinux and <outdir>/config. KERNEL_VERSION, KATA_VERSION and
# KATA_CONFIG_VERSION must match the Makefile.
set -eu

KERNEL_VERSION=6.18.35
KERNEL_SHA256=f78602932219125e211c5f5bfd84edcfd4ec5ce88fc944f8248413f665bef236
KATA_VERSION=4.2.0
KATA_CONFIG_VERSION=202

repo=$(cd "$(dirname "$0")/.." && pwd)
out=${1:-$repo/.out/kernel-hyperv}
mkdir -p "$out"
out=$(cd "$out" && pwd)
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

echo "kernel: fetching linux-$KERNEL_VERSION"
tarball=$work/linux.tar.xz
curl -fsSL -o "$tarball" "https://cdn.kernel.org/pub/linux/kernel/v6.x/linux-$KERNEL_VERSION.tar.xz"
echo "$KERNEL_SHA256  $tarball" | sha256sum -c -
mkdir "$work/src"
tar -xJf "$tarball" -C "$work/src" --strip-components 1
rm "$tarball"

echo "kernel: fetching the Kata $KATA_VERSION kernel config"
kata_config=config-$KERNEL_VERSION-$KATA_CONFIG_VERSION
curl -fsSL "https://github.com/kata-containers/kata-containers/releases/download/$KATA_VERSION/kata-static-$KATA_VERSION-amd64.tar.zst" |
	tar -x --zstd -f - -C "$work" --strip-components 5 "./opt/kata/share/kata-containers/$kata_config"

cd "$work/src"
cp "$work/$kata_config" .config
scripts/kconfig/merge_config.sh -m .config "$repo/kernel/hyperv.config"
make olddefconfig

# merge_config only warns when a value doesn't stick; fail instead.
grep -E '^(CONFIG_|# CONFIG_.* is not set$)' "$repo/kernel/hyperv.config" | while read -r line; do
	grep -qx "$line" .config || { echo "kernel: $line did not stick" >&2; exit 1; }
done || exit 1

echo "kernel: building vmlinux with $(nproc) jobs"
make -j"$(nproc)" vmlinux
cp vmlinux "$out/vmlinux"
cp .config "$out/config"
ls -l "$out"
