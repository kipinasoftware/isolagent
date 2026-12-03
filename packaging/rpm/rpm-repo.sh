#!/bin/sh
# Adds an .rpm to a local copy of the dnf repository at apt.isolagent.dev/rpm,
# signs it, and rebuilds the signed repodata. x86_64 only.
#
# <repo dir>/packages must hold the .rpms already published (the apt workflow
# syncs it down from S3 first). repodata/ is rebuilt from scratch from
# packages/. Keeps the newest $KEEP versions (default 5), signs with gpg's
# default secret key (a passphrase, if any, read from $GPG_PASSPHRASE_FILE),
# and checks the signatures against <key>: RPM-GPG-KEY-isolagent, apt's key
# armored, since rpm imports no other form.
# Needs rpmsign and createrepo_c (Debian/Ubuntu: rpm, createrepo-c).
#
# usage: packaging/rpm/rpm-repo.sh <repo dir> <new .rpm> <key>
set -eu

repo=$1
rpm=$2
key_file=$(cd "$(dirname "$3")" && pwd)/$(basename "$3")
keep=${KEEP:-5}

mkdir -p "$repo/packages"
name=$(rpm -qp --qf '%{NAME}-%{VERSION}-%{RELEASE}.%{ARCH}.rpm' "$rpm")
cp "$rpm" "$repo/packages/$name"
cd "$repo"

# Oldest first; all but the newest $keep go (GNU sort -V and head -n -N)
ls packages/isolagent-*.x86_64.rpm | sort -V | head -n -"$keep" | xargs -r rm --

gpg_args="--batch --pinentry-mode loopback --digest-algo SHA512${GPG_PASSPHRASE_FILE:+ --passphrase-file $GPG_PASSPHRASE_FILE}"
key=$(gpg --list-secret-keys --with-colons | awk -F: '/^fpr/ { print $10; exit }')
# Ubuntu's rpm expects a /usr/bin/gpg2 that Ubuntu doesn't ship
rpmsign --define "__gpg $(command -v gpg)" --define "_gpg_name $key" --define "_gpg_sign_cmd_extra_args $gpg_args" \
	--addsign "packages/$name" >/dev/null

rm -rf repodata
createrepo_c --quiet --general-compress-type gz .
# shellcheck disable=SC2086 # gpg_args is a list
gpg $gpg_args --yes --armor --detach-sign -o repodata/repomd.xml.asc repodata/repomd.xml

# What dnf will do: verify against the published key, not gpg's or rpm's own
db=$(mktemp -d)
trap 'rm -rf "$db"' EXIT
rpmkeys --dbpath "$db" --import "$key_file"
gpg --dearmor < "$key_file" > "$db/keyring.gpg"
for p in packages/*.rpm; do
	rpmkeys --dbpath "$db" --checksig "$p"
done
gpgv --keyring "$db/keyring.gpg" repodata/repomd.xml.asc repodata/repomd.xml
ls packages
