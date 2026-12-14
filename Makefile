# All Go code lives in src/ (its own module root); go -C src runs from there.
.PHONY: all deps assets agentd initrd vmbench isolagent install uninstall vmexec bench release cask deb rpm test sast test-guest clean

# The guest runs on the host's CPU architecture (VMs virtualize, they don't
# emulate): x86_64 on Linux; on a Mac, arm64 on Apple Silicon and amd64 on an
# Intel Mac. The Mac's is read from the hardware, not uname -m, which says
# x86_64 in a shell running under Rosetta on Apple Silicon.
# UNAME_S and UNAME_M can be overridden (make -n UNAME_S=Darwin UNAME_M=x86_64)
# to see another platform's commands; UNAME_M only matters on a Mac.
UNAME_S ?= $(shell uname -s)
UNAME_M ?= $(shell [ "$$(sysctl -n hw.optional.arm64 2>/dev/null)" = 1 ] && echo arm64 || echo x86_64)
ifeq ($(UNAME_S),Linux)
GOARCH_GUEST = amd64
KATA_ARCH = amd64
ALPINE_ARCH = x86_64
else ifeq ($(UNAME_M),x86_64)
GOARCH_GUEST = amd64
KATA_ARCH = amd64
ALPINE_ARCH = x86_64
else
GOARCH_GUEST = arm64
KATA_ARCH = arm64
ALPINE_ARCH = aarch64
endif

KERNEL_VERSION = 6.18.35-202
KATA_VERSION = 4.2.0
ALPINE_ROOTFS = alpine-minirootfs-3.24.2-$(ALPINE_ARCH).tar.gz
# Extra Alpine packages in the initrd, for the image builder: mkfs.ext4 and GNU
# tar, with their libraries. Pinned versions from the v3.24 main repo.
ALPINE_PKGS = e2fsprogs-1.47.4-r0 e2fsprogs-libs-1.47.4-r0 libblkid-2.42.3-r1 libcom_err-1.47.4-r0 \
	libeconf-0.8.3-r0 libuuid-2.42.3-r1 tar-1.35-r5 acl-libs-2.3.2-r1
APK_FILES = $(ALPINE_PKGS:%=assets/apk/%.apk)
INITRD_INPUTS = -rootfs $(CURDIR)/assets/$(ALPINE_ROOTFS) $(APK_FILES:%=-rootfs $(CURDIR)/%) -init $(CURDIR)/bin/agentd

# vmbench (Virtualization.framework) is Mac-only; on Linux isolagent isn't signed.
ifeq ($(UNAME_S),Linux)
all: deps isolagent initrd
else
all: vmbench isolagent initrd
endif

# Linux host dependencies: Cloud Hypervisor (a static release binary, saved in
# BINDIR as cloud-hypervisor; not packaged by most distributions) and virtiofsd
# (from the distribution's package manager). Both are skipped when present.
# Defined for every OS so `make deps` says why it does nothing on a Mac.
CLOUD_HYPERVISOR_VERSION = v54.0

deps:
ifeq ($(UNAME_S),Linux)
	@CLOUD_HYPERVISOR_VERSION=$(CLOUD_HYPERVISOR_VERSION) BINDIR=$(BINDIR) ./scripts/install-deps.sh
else
	@echo "deps: nothing to install on $(UNAME_S)"
endif

# Guest kernel from the Kata Containers static release (virtio-pci, vsock,
# virtio-fs, ext4, overlayfs all built in, no modules): the arm64 Image, the
# amd64 vmlinux ELF for Cloud Hypervisor, or on an Intel Mac the amd64 bzImage
# (vmlinuz), since Virtualization.framework's x86 boot loader won't take the ELF.
# Streams the ~620 MiB tarball and keeps only the kernel, linked as assets/vmlinux.
ifeq ($(UNAME_S)/$(UNAME_M),Darwin/x86_64)
KERNEL_FILE = vmlinuz-$(KERNEL_VERSION)
else
KERNEL_FILE = vmlinux-$(KERNEL_VERSION)
endif

assets/vmlinux:
	mkdir -p assets
	curl -fsSL https://github.com/kata-containers/kata-containers/releases/download/$(KATA_VERSION)/kata-static-$(KATA_VERSION)-$(KATA_ARCH).tar.zst \
		| tar -x --zstd -f - -C assets --strip-components 5 \
			./opt/kata/share/kata-containers/$(KERNEL_FILE) \
			./opt/kata/share/kata-containers/config-$(KERNEL_VERSION)
	ln -sf $(KERNEL_FILE) assets/vmlinux

assets/$(ALPINE_ROOTFS):
	mkdir -p assets
	curl -fsSL -o $@ https://dl-cdn.alpinelinux.org/alpine/v3.24/releases/$(ALPINE_ARCH)/$(ALPINE_ROOTFS)

assets/apk/%.apk:
	mkdir -p assets/apk
	curl -fsSL -o $@ https://dl-cdn.alpinelinux.org/alpine/v3.24/main/$(ALPINE_ARCH)/$*.apk

assets: assets/vmlinux assets/$(ALPINE_ROOTFS) $(APK_FILES)

agentd:
	GOOS=linux GOARCH=$(GOARCH_GUEST) CGO_ENABLED=0 go -C src build -trimpath -ldflags='-s -w' -o $(CURDIR)/bin/agentd ./guest/agentd

initrd: agentd assets
	mkdir -p .out
	go -C src run ./cmd/mkinitrd $(INITRD_INPUTS) -o $(CURDIR)/.out/initrd.cpio

# Virtualization.framework refuses to run without this entitlement; an ad-hoc
# signature is enough for local use.
vmbench:
	go -C src build -o $(CURDIR)/bin/vmbench ./cmd/vmbench
	codesign --force --sign - --entitlements vz.entitlements bin/vmbench

# --version prints the release: the tag, or the tag plus commits since and -dirty.
RELEASE = $(shell git describe --tags --always --dirty 2>/dev/null)

# Linux builds without cgo: nothing needs it, and a static binary runs on any
# distribution regardless of glibc. macOS needs cgo (Virtualization.framework).
ifeq ($(UNAME_S),Linux)
ISOLAGENT_ENV = CGO_ENABLED=0
endif

isolagent:
	$(ISOLAGENT_ENV) go -C src build -ldflags '-X main.release=$(RELEASE)' -o $(CURDIR)/bin/isolagent ./cmd/isolagent
ifneq ($(UNAME_S),Linux)
	codesign --force --sign - --entitlements vz.entitlements bin/isolagent
endif

# Puts isolagent on your PATH as a symlink (not a copy): the binary finds the
# kernel, initrd and images in this repo through the link. BINDIR=... to change.
BINDIR ?= $(HOME)/.local/bin

install: isolagent
	mkdir -p $(BINDIR)
	ln -sfn $(CURDIR)/bin/isolagent $(BINDIR)/isolagent
	@case ":$$PATH:" in *":$(BINDIR):"*) ;; *) echo "note: $(BINDIR) isn't on your PATH. Ubuntu's ~/.profile adds ~/.local/bin only if it exists at login: run 'source ~/.profile' or log in again. zsh doesn't read ~/.profile: add 'export PATH=\"$(BINDIR):\$$PATH\"' to ~/.zshrc";; esac

# Removes the link only if it points into this repo.
uninstall:
	@if [ "$$(readlink $(BINDIR)/isolagent)" = "$(CURDIR)/bin/isolagent" ]; then rm $(BINDIR)/isolagent && echo "removed $(BINDIR)/isolagent"; else echo "$(BINDIR)/isolagent isn't this repo's link: left alone"; fi

vmexec:
	go -C src build -o $(CURDIR)/bin/vmexec ./cmd/vmexec
ifneq ($(UNAME_S),Linux)
	codesign --force --sign - --entitlements vz.entitlements bin/vmexec
endif

bench: all
	./bin/vmbench $(ARGS)

# Release tarball, laid out like this repo (isolagent finds its files next to
# itself): bin/isolagent and bin/agentd, the kernel and its config, the initrd,
# the example flavors and agent skills. On the Mac, signed with SIGN_IDENTITY (hardened runtime)
# and notarized with NOTARY_ARGS; an empty NOTARY_ARGS skips notarizing.
SIGN_IDENTITY ?= Developer ID Application: Kipina Software Oy (2TJU5V4276)
NOTARY_ARGS ?= --keychain-profile kipina
DIST = .out/dist/isolagent-$(RELEASE)-$(if $(filter Linux,$(UNAME_S)),linux,darwin)-$(GOARCH_GUEST)

release: isolagent initrd
	@case "$(RELEASE)" in *dirty*) echo "release: commit or stash your changes first ($(RELEASE))"; exit 1;; esac
	rm -rf $(DIST) && mkdir -p $(DIST)/bin $(DIST)/assets $(DIST)/.out
	cp bin/isolagent bin/agentd $(DIST)/bin/
	cp -L assets/vmlinux assets/config-$(KERNEL_VERSION) $(DIST)/assets/
	cp .out/initrd.cpio $(DIST)/.out/
	cp -R examples scripts skills doc LICENSE README.md $(DIST)/
ifneq ($(UNAME_S),Linux)
	codesign --force --timestamp --options runtime --entitlements vz.entitlements --sign "$(SIGN_IDENTITY)" $(DIST)/bin/isolagent
	@if [ -n "$(NOTARY_ARGS)" ]; then \
		ditto -c -k $(DIST)/bin/isolagent $(DIST).zip && \
		xcrun notarytool submit $(DIST).zip $(NOTARY_ARGS) --wait | tee $(DIST).notary.log && \
		grep -q 'status: Accepted' $(DIST).notary.log; s=$$?; rm -f $(DIST).zip $(DIST).notary.log; exit $$s; \
	fi
endif
	COPYFILE_DISABLE=1 tar -C .out/dist -czf $(DIST).tar.gz $(notdir $(DIST))
	shasum -a 256 $(DIST).tar.gz

# Packages from the release tree: the Homebrew cask (Mac) and the .deb (Linux).
# Run after make release; RELEASE must be the same tag.
cask:
	@[ "$(GOARCH_GUEST)" = arm64 ] || { echo "cask: the cask is for Apple Silicon; this build is $(GOARCH_GUEST)"; exit 1; }
	sed -e '/^cask /,$$!d' -e 's/@VERSION@/$(RELEASE:v%=%)/' -e "s/@SHA256@/$$(shasum -a 256 $(DIST).tar.gz | cut -d' ' -f1)/" \
		packaging/homebrew/isolagent.rb > $(DIST).cask.rb
	@echo $(DIST).cask.rb

deb:
	sh packaging/deb/build.sh $(DIST) $(RELEASE:v%=%)

rpm:
	sh packaging/rpm/build.sh $(DIST) $(RELEASE:v%=%)

test:
	go -C src test ./...

# Static analysis: gosec (high severity; see .github/workflows/security.yml for
# the excluded rules) and govulncheck. Runs in CI on every push and PR.
GOSEC_VERSION = v2.29.0
GOVULNCHECK_VERSION = v1.9.0

sast:
	cd src && go run github.com/securego/gosec/v2/cmd/gosec@$(GOSEC_VERSION) -quiet -severity high -exclude=G104,G304 ./...
	cd src && go run golang.org/x/vuln/cmd/govulncheck@$(GOVULNCHECK_VERSION) ./...

# agentd's tests built for Linux and run inside a VM as root, where Linux-only
# behavior (ptys, chroot, switching users) is real. Plain `make test` runs
# them on the Mac, where those parts behave differently or skip.
test-guest: agentd vmexec assets
	mkdir -p .out/console
	GOOS=linux GOARCH=$(GOARCH_GUEST) CGO_ENABLED=0 go -C src test -c -o $(CURDIR)/bin/agentd.test ./guest/agentd
	go -C src run ./cmd/mkinitrd $(INITRD_INPUTS) -add $(CURDIR)/bin/agentd.test:agentd.test -o $(CURDIR)/.out/initrd-test.cpio
	./bin/vmexec -initrd .out/initrd-test.cpio /agentd.test -test.v -test.count=1

clean:
	rm -rf bin .out
