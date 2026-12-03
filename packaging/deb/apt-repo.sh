#!/bin/sh
# Adds a .deb to a local copy of the apt repository at apt.isolagent.dev and
# rebuilds its signed indexes: suite "stable", component "main", amd64 only.
#
# <repo dir>/pool must hold the .debs already published (the apt workflow syncs
# it down from S3 first). dists/ is rebuilt from scratch from pool/, so nothing
# else of the old repository is needed. Keeps the newest $KEEP versions
# (default 5), signs with gpg's default secret key (a passphrase, if any, read
# from $GPG_PASSPHRASE_FILE), and checks the signature against <keyring>.
#
# usage: packaging/deb/apt-repo.sh <repo dir> <new .deb> <keyring>
set -eu

repo=$1
deb=$2
keyring=$(cd "$(dirname "$3")" && pwd)/$(basename "$3")
keep=${KEEP:-5}

pool=pool/main/i/isolagent
version=$(dpkg-deb --field "$deb" Version)
mkdir -p "$repo/$pool"
cp "$deb" "$repo/$pool/isolagent_${version}_amd64.deb"
cd "$repo"

# Oldest first; all but the newest $keep go (GNU sort -V and head -n -N)
ls "$pool"/isolagent_*_amd64.deb | sort -V | head -n -"$keep" | xargs -r rm --

rm -rf dists
dir=dists/stable/main/binary-amd64
mkdir -p "$dir"
# MD5 and SHA1 aren't trusted by apt any more; SHA256 and SHA512 are kept
hashes="-o APT::FTPArchive::MD5=false -o APT::FTPArchive::SHA1=false"
apt-ftparchive $hashes packages pool > "$dir/Packages"
gzip -9nk "$dir/Packages"
# Written outside dists/stable first, or the Release file would list itself
apt-ftparchive $hashes \
	-o APT::FTPArchive::Release::Origin=isolagent \
	-o APT::FTPArchive::Release::Label=isolagent \
	-o APT::FTPArchive::Release::Suite=stable \
	-o APT::FTPArchive::Release::Codename=stable \
	-o APT::FTPArchive::Release::Architectures=amd64 \
	-o APT::FTPArchive::Release::Components=main \
	-o "APT::FTPArchive::Release::Description=isolagent, coding agents in microVMs" \
	release dists/stable > Release.new
mv Release.new dists/stable/Release

sign() {
	gpg --batch --yes --pinentry-mode loopback \
		${GPG_PASSPHRASE_FILE:+--passphrase-file "$GPG_PASSPHRASE_FILE"} \
		--digest-algo SHA512 "$@"
}
sign --clearsign -o dists/stable/InRelease dists/stable/Release
sign --armor --detach-sign -o dists/stable/Release.gpg dists/stable/Release

# What apt will do: verify against the published keyring, not gpg's own keys
gpgv --keyring "$keyring" dists/stable/InRelease
gpgv --keyring "$keyring" dists/stable/Release.gpg dists/stable/Release
ls "$pool"
