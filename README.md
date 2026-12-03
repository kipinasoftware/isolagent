# isolagent

**Isolated agents.** isolagent runs coding agents (Claude Code, opencode, the Cursor CLI) on macOS (Apple Silicon)
or Linux (x86_64), each in its own lightweight Linux **microVM** with its own kernel. The VM has
**no network card**: its only way out is an egress gate on the host that allows listed domains and
logs every request. Your tokens stay on the host, and the agent never gets root.

```sh
cd ~/git/my-project
isolagent run                 # the built flavor in a fresh microVM, the project as /work
```

- **A kernel per agent.** Apple Virtualization.framework via [`Code-Hex/vz`](https://github.com/Code-Hex/vz)
  on a Mac, KVM with [Cloud Hypervisor](https://www.cloudhypervisor.org/) on Linux. A VM is ready in
  about 120 ms (measured on a Mac).
- **Deny by default.** No NIC; HTTP(S) only through the gate, by domain; every decision logged.
- **Credentials stay on the host.** The sandbox gets a placeholder `GH_TOKEN`; the gate adds the
  real token on the way to GitHub only.
- **Images from your Dockerfile, without Docker.** isolagent has its own Dockerfile builder,
  which runs in a builder VM.
- **Containers inside, still no root.** Rootless Docker, so testcontainers and `docker build` work
  in the sandbox.

---

## Contents

- [Getting started](#getting-started) · the [FAQ](FAQ.md) answers the "why does it do that" questions
  - [Windows (native, Hyper-V)](#windows-native-hyper-v)
  - [Windows (WSL2)](#windows-wsl2)
- [Commands](#commands)
- [How it works](#how-it-works)
- [Security model](#security-model)
- [Egress: rules, log and runtime changes](#egress-rules-log-and-runtime-changes)
- [Credentials](#credentials)
- [Per-project model access](#per-project-model-access)
- [Amazon Bedrock](#amazon-bedrock)
- [Host ports: tunnels and publishing](#host-ports-tunnels-and-publishing)
- [Docker inside the sandbox](#docker-inside-the-sandbox)
- [Headless use: driving isolagent from a program](#headless-use-driving-isolagent-from-a-program)
- [Configuration: which file holds what](#configuration-which-file-holds-what)
- [Settings: a flavor's `isolagent.toml`, a project's `.isolagent.toml`](#settings-a-flavors-isolagenttoml-a-projects-isolagenttoml)
- [Flavors and images](#flavors-and-images)
  - [Writing a flavor](#writing-a-flavor)
  - [A flavor in the project](#a-flavor-in-the-project)
- [Files on the host](#files-on-the-host)
- [Development](#development)
- [Performance](#performance)
- [Limitations and known gaps](#limitations-and-known-gaps)
- [Maintainer and license](#maintainer-and-license)

---

## Getting started

isolagent ships no agent images: you describe them yourself, as a Dockerfile per agent (a
**flavor**). So a first setup has four parts: install isolagent, let `isolagent init` write the
config and the example flavors, adjust them, build the image. After that, using it is `cd` into a
project and `isolagent run`.

### 1. Check the requirements

**macOS**

- A Mac with **Apple Silicon** and a recent macOS. Nothing else: Virtualization.framework is part
  of macOS.

**Linux**

- An **x86_64** machine with **KVM**: `/dev/kvm` must be usable by your user (usually by being in
  the `kvm` group).
- **`cloud-hypervisor`** and **`virtiofsd`**. On Arch: `virtiofsd` from `extra`, and
  `cloud-hypervisor-bin` from the AUR. On Ubuntu: `virtiofsd` from apt, and Cloud Hypervisor's
  static release binary from GitHub (it isn't packaged). On Fedora: `sudo dnf install virtiofsd`,
  and the same static binary (`cloud-hypervisor-static` from the GitHub releases, saved as
  `cloud-hypervisor` somewhere on your `PATH`, such as `~/.local/bin`). Arch's `cloud-hypervisor-static`,
  `/usr/lib/virtiofsd` and `/usr/libexec/virtiofsd` are found automatically. For other locations,
  set `ISOLAGENT_CLOUD_HYPERVISOR` and `ISOLAGENT_VIRTIOFSD` to the full paths.
- For [read-only folders](#settings-a-flavors-isolagenttoml-a-projects-isolagenttoml) (`read_only`,
  `--read-only`), **`virtiofsd` 1.11 or later**. Ubuntu 24.04 ships 1.10: `scripts/install-virtiofsd.sh`
  (run by `make deps` and `install-deps.sh`) then downloads virtiofsd's static release into
  `~/.local/bin`, which isolagent prefers over the distribution's, or into `/usr/local/bin` where
  AppArmor restricts user namespaces (see below). With an older one, a sandbox with a read-only
  folder doesn't start, and says so; everything else works.
- **Unprivileged user namespaces** and `newuidmap` (the `uidmap` package on Debian and Ubuntu),
  which `virtiofsd` uses to sandbox itself. The default on Arch and Fedora (`newuidmap` comes with
  `shadow-utils` there); Ubuntu 24.04 and later restrict
  them, see [Ubuntu and AppArmor](#ubuntu-and-apparmor).
- Linear, Anthropic and Bedrock keys come from environment variables, else from the Secret Service
  keyring through `secret-tool` (`libsecret-tools` on Ubuntu, `libsecret` on Arch and Fedora);
  see [Credentials](#credentials).

**Windows:** two ways. Natively, on Hyper-V: isolagent.exe runs on Windows itself and starts its
microVMs with Hyper-V, built from source for now; see
[Windows (native, Hyper-V)](#windows-native-hyper-v). Or Windows 11 with WSL2 runs the Linux
build, in a Linux distribution of WSL's; see [Windows (WSL2)](#windows-wsl2).

**Both, optional:** `gh auth login` (GitHub inside the sandbox, without your token entering it) and
`git config --global user.name` / `user.email` (the commit author inside). isolagent reads the
token with `gh auth token`, which needs gh 2.17 or later: Ubuntu 22.04's own `gh` is 2.4, so
take gh from [cli.github.com](https://cli.github.com/) there, or set `GH_TOKEN`.

No Docker or root is needed. Building from source also needs Go (see step 2).

#### Ubuntu and AppArmor

`virtiofsd` sandboxes itself in unprivileged user namespaces. Ubuntu 24.04 and later confine those
with AppArmor (`kernel.apparmor_restrict_unprivileged_userns=1`), and `virtiofsd` 1.10 there also
needs `newuidmap`. What I saw on Ubuntu 24.04.5 with `virtiofsd` 1.10.0, as a normal user:

- Without the `uidmap` package, `virtiofsd` stops with `failed to execute newuidmap`. Install it:
  `sudo apt install uidmap virtiofsd`.
- Ubuntu's `virtiofsd` package ships an AppArmor profile that allows user namespaces for
  `/usr/libexec/virtiofsd`. With that binary (isolagent looks there) nothing else is needed.
- A `virtiofsd` at any other path (built from source, `/usr/local/bin`, `~/.cargo/bin`) is refused:
  it prints `Error entering sandbox: CleanMount(... Permission denied)`, and the kernel log has
  `apparmor="DENIED" operation="mount" profile="unprivileged_userns"`. Give that one binary a
  profile, modelled on the one Ubuntu ships, with its real path:

  ```
  # /etc/apparmor.d/isolagent-virtiofsd
  abi <abi/4.0>,
  include <tunables/global>

  profile isolagent-virtiofsd /usr/local/bin/virtiofsd flags=(unconfined) {
    userns,
  }
  ```

  then `sudo apparmor_parser -r /etc/apparmor.d/isolagent-virtiofsd`, and set
  `ISOLAGENT_VIRTIOFSD` to the path if it isn't on `PATH`. `scripts/install-virtiofsd.sh` does
  this itself, with sudo, when it downloads virtiofsd and the restriction is on: it puts that
  binary in `/usr/local/bin`, not `~/.local/bin`. A profile on a file you can write would let any
  process of yours replace it and get unrestricted user namespaces. The profile allows user namespaces for
  that binary only (other programs stay restricted, and it adds no confinement of its own), and
  it is loaded again when AppArmor restarts. Don't turn the sysctl off: that weakens every
  program on the system.

isolagent's own error says which of the two failed. Both cases, and a full `isolagent run` with
each fix, were checked on Ubuntu 24.04.5.

#### Windows (native, Hyper-V)

isolagent.exe runs on Windows itself and starts its microVMs through Hyper-V's Host Compute
Service (HCS), with no WSL in between at run time. It's new: there is no release build yet, so
it's built from source, and WSL builds its Linux parts. Checked on:

- **Windows Server 2025**, 2026-12-02: a 4-vCPU, 16 GiB EC2 instance with nested virtualization.
  `isolagent build claude-sandbox` in 32 s, `run` with Claude Code's UI in a console, `up`, `exec`
  and `down`, `/work`, read-only folders, git worktrees, the egress gate and credentials.
- **Windows 11 Home**, 2026-12-03: on hardware (Intel i9-13950HX), without the Hyper-V feature,
  unelevated, as a member of Hyper-V Administrators. `build` in 71 s and `up` in about 2 s; `run`
  in Windows Terminal (resizing, Ctrl-C), `exec` and `down`; `/work` and a read-only folder; the
  egress gate; GitHub and Credential Manager keys as placeholders. All of it with WSL shut down.

Requirements:

- **x86_64 and the Virtual Machine Platform.** isolagent needs only Hyper-V's Host Compute
  Service, which Windows 10 and 11, Home included, have once the Virtual Machine Platform is on,
  as it is wherever WSL2 is installed (only Windows 11 was tried). Check with
  `Get-Service vmcompute`. Without WSL:
  `Enable-WindowsOptionalFeature -Online -FeatureName VirtualMachinePlatform` (elevated), then
  restart. The Hyper-V *feature* (Pro and up) isn't needed. It adds only management tools
  (Hyper-V Manager, virtual switches) that isolagent doesn't use, and Pro with it on wasn't
  tried. Microsoft doesn't document HCS on Home as such, though WSL2 depends on it. On Windows
  Server: `Install-WindowsFeature Hyper-V -IncludeManagementTools -Restart`. In a VM (a cloud
  instance, say), the VM needs nested virtualization.
- **Membership of the Hyper-V Administrators group, or an elevated terminal.** Hyper-V lets only
  those start VMs; anyone else gets "Insufficient privileges. Only administrators or users that
  are members of the Hyper-V Administrators user group are permitted …". The group exists on
  Home too. Add yourself once, in an elevated terminal:
  `Add-LocalGroupMember -Group "Hyper-V Administrators" -Member $env:USERNAME`. Then
  **sign out of Windows and in again**: a new membership reaches your processes only at sign-in,
  so restarting the terminal isn't enough (`whoami /groups` lists it once it has). After that,
  isolagent runs in an ordinary terminal.
- **Go 1.26** ([go.dev](https://go.dev/dl/)) and **Git for Windows**.
- **WSL2 with a distribution** (`wsl --install Ubuntu-24.04`), only to build: the guest kernel,
  with Hyper-V's drivers, is built from the kernel's source, and the image builder's Alpine files
  are fetched with the Makefile. In it, `sudo apt install build-essential flex bison bc libelf-dev libssl-dev ccache curl zstd`.

Then, from a clone (here in `%UserProfile%\isolagent`):

```sh
# in WSL, in the same repository through /mnt/c: about 10 minutes the first time
cd /mnt/c/Users/<you>/isolagent
KERNEL_BUILD_DIR=~/linux make windows-assets
```

```powershell
# in PowerShell, back on Windows: bin\isolagent.exe, the guest agent and the builder initrd
powershell -ExecutionPolicy Bypass -File scripts\build-windows.ps1
```

Put `%UserProfile%\isolagent\bin` on your `PATH` (in System settings, or
`[Environment]::SetEnvironmentVariable('Path', [Environment]::GetEnvironmentVariable('Path','User') + ';' + "$env:USERPROFILE\isolagent\bin", 'User')`,
then open a new terminal): the binary finds the kernel and initrd next to
itself, in the repository, as on the other platforms. From there, steps 3 to 6 are the same, with
Windows paths. `KERNEL_BUILD_DIR` keeps the kernel source in one place, so ccache makes a rebuild
after a kernel config change quick; `make windows-assets` rebuilds the kernel only when
`kernel/` or its script changed.

What differs from Linux and macOS:

- **Folders appear at a Linux path.** `/work` is the project as everywhere, but a folder shared at
  its own path (`--same-path`, `--share`, `--read-only`, `read_only`, a worktree's repository)
  appears as Git Bash names it: `C:\Users\me\git\data` is `/c/Users/me/git/data` in the sandbox.
  Network paths (`\\server\share`) can't be shared. Hyper-V serves the folders over Plan 9; a
  read-only folder is refused writes by Hyper-V itself. On the Windows 11 machine above, a small
  file takes about 1–1.4 ms to create or read, and bulk transfers run at about 140 MB/s writing
  and 350 MB/s reading. That's workable, but far slower than the VM's own disk, so
  small-file-heavy work in `/work` (`npm install`, say) pays about a millisecond a file; it hasn't
  been measured against Linux or WSL2 yet. In the EC2 instance, with nested virtualization, it was
  about 2.5 ms and 80 MiB/s.
- **Git takes your repositories as Git for Windows does.** Files made on Windows have no Linux
  owner (they show as root's), and Git for Windows checks text files out with CRLF, so the sandbox's
  git gets `safe.directory=*` and your `core.autocrlf`. A worktree's `.git` file, which Git for
  Windows writes with a `C:/…` path, is shown in the sandbox with the Linux one; the file on disk
  is left as it is.
- **Symlinks made in the sandbox.** They resolve inside the sandbox, as everywhere: `/c/Windows`
  or `../..` there never reaches past the shared folder. On disk most become WSL-style links,
  which Windows programs don't open, but a relative link to a folder inside the share becomes a
  real NTFS symlink, which they follow, and moving it can leave it pointing out of the project. A
  sandbox can also make a link loop, which `dir /S` follows until the path is too long and
  Windows PowerShell 5.1's `Get-ChildItem -Recurse` follows without end. Be wary of running
  recursive Windows tools on a shared folder the sandbox has written to, as you would of
  following its symlinks on Linux or macOS.
- **Images are VHDX files** (`%AppData%\isolagent\images\<flavor>.vhdx`), each run on a
  differencing disk of its own, deleted when it stops.
- **Keys come from the Credential Manager** instead of a keychain: see
  [Credentials](#credentials). `gh auth token` and `git config --global` work as elsewhere. isolagent
  runs `gh` from the `PATH` it was started with, so after installing gh, open a new terminal.
- **The console.** In a pseudo console, which is what Windows Terminal gives programs, `run` and
  `exec` draw the agent's UI, resizing the window resizes it, and Ctrl-C and Ctrl-Z reach the
  program inside. Checked by hand in Windows Terminal on Windows 11; the classic console window
  wasn't tried.
- **Config and data.** The config is `%UserProfile%\.config\isolagent\config.toml`, the rest is in
  `%AppData%\isolagent`, and sandboxes' sockets are in `%TEMP%\isolagent`.

#### Windows (WSL2)

To keep to the released Linux build, without building the native one from source (Windows 11
Home runs [the native build](#windows-native-hyper-v) too): WSL2 is a Linux VM,
and on Windows 11 it has nested virtualization: `/dev/kvm` exists inside it, so the Linux build runs there unchanged, its microVMs
nested in WSL's VM. Checked on 2026-12-02 on Windows 11 with WSL 2.7.12 and an Intel i9-13950HX,
in fresh Ubuntu 24.04, Ubuntu 22.04, Debian 13 and Arch distributions: `make deps`,
`make && make install`, `isolagent build claude-sandbox`, `up`, `exec` and `down`, `/work`, a
read-only folder, and the egress gate.

- **Windows 11** and a CPU with nested virtualization (Intel VT-x or AMD-V; only Intel was tried). Check
  inside WSL with `ls -l /dev/kvm`. If it's missing, put `nestedVirtualization=true` under
  `[wsl2]` in `%UserProfile%\.wslconfig` and run `wsl --shutdown`. Managed Windows setups can turn
  it off.
- **A distribution** such as Ubuntu 24.04 (`wsl --install Ubuntu-24.04`). Ubuntu 22.04, Debian 13
  and Arch work too: `make deps` installs the distribution's virtiofsd, or downloads one where it's
  missing (22.04) or too old (24.04). A new distribution asks for a user and password the first
  time it starts, so start it once in a terminal (`wsl -d Ubuntu-24.04`) before anything else.
- **The `kvm` group**: `sudo usermod -aG kvm $USER`, then `wsl --shutdown` from Windows (closing
  the terminal isn't enough) and open WSL again.
- **Several distributions share one `/dev/kvm`.** Each one's udev sets the device's group to its
  own `kvm` group's id, which differs between distributions (109 on Ubuntu 22.04, 993 on a fresh
  Ubuntu 24.04, 992 on Debian 13). The distribution started last wins, and in the others
  isolagent fails with the `/dev/kvm` hint although you're in `kvm`. Compare `ls -ln /dev/kvm`
  with `getent group kvm`, and give `kvm` the same id everywhere (`sudo groupmod -g <id> kvm`), or
  run isolagent from one distribution only.
- Then the Linux steps as they are. From source, Go 1.26 comes from [go.dev](https://go.dev/dl/):
  Ubuntu's `golang` is older.
- **Keep projects in the WSL filesystem** (`~/…`), not under `/mnt/c`. A project on the Windows
  drive starts, but every file access crosses two file-sharing layers (virtio-fs, then WSL's to
  Windows). Measured in the sandbox, on `~` and `/mnt/c`: writing 2000 small files 0.68 s and
  16 s, reading them 0.36 s and 1.7 s, 20 `ls -l` 0.16 s and 2.2 s. Deleting those 2000 files with
  `rm -rf` in the sandbox also failed there, with "Directory not empty".

A sandbox started in 1.3–1.6 s (`up` until sessions can be opened) and the example flavor built in
1m39s, within the 1–2 minutes of step 5. Also checked, in Ubuntu 22.04:

- **The interactive `run`,** in Windows Terminal. The agent's UI draws, resizing the window
  resizes it, Ctrl-C reaches the program inside rather than ending the session, and leaving it
  stops the VM.
- **Credentials.** With `gh` logged in, `git ls-remote` of a private repository and GitHub's API
  work inside, and the sandbox only sees the placeholder `GH_TOKEN`. Ubuntu 22.04's own `gh` is
  too old for this (see [Check the requirements](#1-check-the-requirements)). Keys from
  environment variables (`LINEAR_API_KEY` and the rest) work as on Linux, and so does the
  Secret Service, after
  `sudo apt install gnome-keyring libsecret-tools dbus-user-session` and a `wsl --shutdown` (the
  session bus starts at the next login). The first `secret-tool store` creates the keyring and
  asks for its password in a window that WSLg shows on Windows. WSL starts with the keyring
  locked, so the first start after it asks for that password again, in the same kind of window.
- **Editors on Windows.** `isolagent run --flavor cursor-sandbox -p 2222` in WSL is reachable from
  Windows at `127.0.0.1:2222`: WSL forwards localhost by default (`networkingMode=nat`), and
  nothing was needed in `.wslconfig` or the firewall. Windows' `ssh` and VS Code's Remote-SSH
  connected with the host entry from [Editors over SSH](#editors-over-ssh-cursor-vs-code-copilot),
  with the key's Windows path as `IdentityFile`, and the agent wasn't forwarded (`ssh-add -l`
  failed inside). Windows' OpenSSH refuses a private key that others can read, which a key made
  from WSL under `/mnt/c` is: keep it in `%UserProfile%\.ssh`, or narrow it with
  `icacls <key> /inheritance:r /grant:r "%USERNAME%:F"`. Cursor on Windows and WSL's
  `networkingMode=mirrored` weren't tried.
- **AMD CPUs** weren't tried: only Intel.

### 2. Install isolagent

**macOS, with Homebrew.** The signed and notarized release, with the guest kernel and the builder
initrd:

```sh
brew install kipinasoftware/tap/isolagent
brew upgrade --cask isolagent     # later, for a new release
```

**Linux, from a release.** Each release has an x86_64 tarball with the binary, the guest kernel
and the builder initrd, so there's nothing to build. Cloud Hypervisor and virtiofsd from step 1 are
still needed: `scripts/install-deps.sh` in the tarball installs both (Cloud Hypervisor's static
binary into `~/.local/bin`, and virtiofsd with your package manager, or its static release when
the package is older than 1.11). isolagent finds that Cloud
Hypervisor even when `~/.local/bin` isn't on `PATH` yet. If the script warns about `/dev/kvm`, run
`sudo usermod -aG kvm $USER` and **log out and in again**: group changes reach only new logins, and
until then `isolagent build` and `up` fail with a "needs access to /dev/kvm" hint.

```sh
v=v1.9.0   # the latest release: https://github.com/kipinasoftware/isolagent/releases/latest
mkdir -p ~/.local/share/isolagent ~/.local/bin
curl -fsSL https://github.com/kipinasoftware/isolagent/releases/download/$v/isolagent-$v-linux-amd64.tar.gz \
  | tar -xz -C ~/.local/share/isolagent
ln -sfn ~/.local/share/isolagent/isolagent-$v-linux-amd64/bin/isolagent ~/.local/bin/isolagent
~/.local/share/isolagent/isolagent-$v-linux-amd64/scripts/install-deps.sh
```

The binary finds the kernel and initrd next to itself, through the link, so keep the directory. To
upgrade, run the same lines with the new version: the link moves to it, and the old directory can
be deleted.

**From source.** Needs Go 1.26, `make`, `curl`, GNU `tar` and `zstd` (on Fedora:
`sudo dnf install golang make curl tar zstd`), and on macOS Xcode's command line tools
(`xcode-select --install`), for cgo and `codesign`.

```sh
git clone git@github.com:kipinasoftware/isolagent.git ~/git/isolagent
cd ~/git/isolagent
make assets      # one-time downloads: the guest kernel (arm64 on macOS, x86_64 on Linux), Alpine minirootfs + a few pinned apks
make all         # on Linux, first `make deps` (Cloud Hypervisor into BINDIR, virtiofsd via your package manager); then bin/isolagent (codesigned on the Mac), bin/agentd, the builder initrd, bin/vmbench (Mac only)
make install     # a symlink in ~/.local/bin (BINDIR=... to change); make uninstall removes it
```

Without Homebrew, `~/.local/bin` must be on your `PATH`. Check with `isolagent ps`: it should
complain that `flavors_dir` isn't set, which steps 3 and 4 fix. On Ubuntu and Debian, `~/.profile`
adds `~/.local/bin` to `PATH` only if it exists when you log in, so right after the first install
the shell you're in says `isolagent: command not found`: run `source ~/.profile`
(or log in again) once. zsh doesn't read `~/.profile`, so with zsh add
`export PATH="$HOME/.local/bin:$PATH"` to `~/.zshrc` instead. `make install` prints a note when
`~/.local/bin` isn't on `PATH`.

On the Mac, the binary must stay codesigned with `vz.entitlements` (Virtualization.framework
refuses to run without it), so always build with `make`, not `go build`. On Linux nothing is
signed, and `make all` doesn't build `vmbench`. Either way, it finds the kernel and initrd
next to itself, in this repository (`assets/`, `.out/`); built images go to `<data>/images/`.

### 3. `isolagent init`

```sh
isolagent init                       # or: isolagent init --flavors-dir ~/somewhere/else
```

It writes `~/.config/isolagent/config.toml` with every setting present and commented out except
the required `flavors_dir`, and copies the example flavors into `~/isolagent-flavors/`: a minimal
Claude Code image, a minimal opencode image and a minimal Cursor CLI image (Debian, git, zsh, the
agent). It never overwrites
what exists, so it's safe to run again. `isolagent init --project` writes a commented
`.isolagent.toml` into a project.

```
~/isolagent-flavors/
  claude-sandbox/                 # the flavor's name: "claude" picks the agent
    Dockerfile                    # what's installed in the sandbox
    entrypoint.sh                 # copies your own CLAUDE.md and settings in, then runs the agent
    isolagent.toml                # the flavor's settings: what the sandbox may reach (Anthropic and GitHub)
  cursor-sandbox/
  opencode-sandbox/
```

Each flavor directory holds a `Dockerfile`, an `entrypoint.sh` and an `isolagent.toml` (what the
sandbox may reach). Keep it outside this repository, since it's yours to change. Add the tools
your projects need to the `Dockerfile`, and the domains they reach to the `allow` list in
`isolagent.toml`. For a second flavor of the same agent (another repository with different tools),
copy it under another name, e.g. `claude-second-sandbox` ([how names work](#flavors-and-images)).
[Writing a flavor](#writing-a-flavor) has what isolagent expects from either agent.

In the commands below, `<flavor>` is the one you use: `claude-sandbox`, `opencode-sandbox` or
`cursor-sandbox`, or a name you copied. So `isolagent build <flavor>` is e.g. `isolagent build cursor-sandbox`.

### 4. Adjust the config

Open `~/.config/isolagent/config.toml` and uncomment what your flavor needs. VM size and `[aws]`
are shared. `[vertex]` and `[bedrock]` are for Claude Code and opencode only; skip them for the
Cursor CLI. First login for each flavor is in the [table after you run it](#which-flavor-login-and-extras).
Every key is explained in the file and in [Configuration](#configuration-which-file-holds-what).

### 5. Build the image

```sh
isolagent build <flavor>          # e.g. isolagent build claude-sandbox
                                  # 1–2 minutes -> <data>/images/claude-sandbox.ext4
```

Rebuild after changing the Dockerfile, or after pulling a new isolagent (agentd lives in the image).

### 6. Run it

```sh
cd ~/git/my-project
isolagent run                     # <flavor> in a fresh microVM, the project as /work
```

If `<flavor>` is the only image built, `run` uses it. If several are built, pass `--flavor <flavor>`
(`--flavor` defaults to `claude-sandbox`).

The first time, log in as in the table below. The login is kept on the host and reused by every
later sandbox of that flavor.

#### Which flavor: login and extras

| `<flavor>` | First login | Notes |
|---|---|---|
| `claude-sandbox` | `/login` inside the agent, or `$CLAUDE_CODE_OAUTH_TOKEN` / `$ANTHROPIC_API_KEY` on the host | `[vertex]` or `[bedrock]` in `config.toml` if you use them |
| `opencode-sandbox` | opencode's own login / `/connect` | Vertex and Bedrock apply the same way |
| `cursor-sandbox` (CLI) | `cursor-agent login`, or `$CURSOR_API_KEY` on the host | Models go through Cursor's backend; Vertex and Bedrock do not apply. After `api2.cursor.sh` the session token lives in the guest |
| `cursor-sandbox` (Cursor IDE, VS Code, Copilot) | the editor's login on the **host** | Same image. Extra steps: [Editors over SSH](#editors-over-ssh-cursor-vs-code-copilot) (`authorized_keys`, uncomment download hosts, `isolagent run -p 2222`). Terminal, file edits and tools run in the VM; model traffic stays on the host. Copilot in VS Code is not yet checked end to end |
| `cursor-desktop` (Cursor IDE in the VM) | the IDE's login, opened in the host's browser | `--shell -p 5901`, then `open vnc://127.0.0.1:5901`: [The Cursor IDE in the sandbox](#the-cursor-ide-in-the-sandbox). All its traffic, model requests included, passes the gate |

In a second terminal, in the same project folder:

```sh
isolagent exec                 # a zsh in the same sandbox
isolagent egress-log           # watch what it reaches, live, in color
isolagent ps                   # running sandboxes
isolagent top                  # live CPU, memory, disk and egress of each
isolagent down                 # stop it (or just quit the agent)
```

**Something can't connect?** `isolagent egress-log --summary` shows the denied domain;
`isolagent allow <domain>` lets this sandbox reach it until it stops, and adding it to the flavor's
`isolagent.toml` lets every sandbox reach it, with no restart (see [Egress](#egress-rules-log-and-runtime-changes)).

## Commands

All commands that take `[dir|name]` act on the sandbox for the current directory by default. You
can also give a project directory or an instance name from `isolagent ps`. `--flavor` narrows a
lookup to one flavor; without it, every flavor in `flavors_dir` is searched.

| Command | What it does |
|---|---|
| `isolagent init [--flavors-dir dir]` | Write `config.toml` with every key commented, and the example flavors. `--project [dir]` writes a project's `.isolagent.toml`. Never overwrites. |
| `isolagent run [flags] [dir]` | Start the flavor's agent in a sandbox for `dir` (default: here). If one is already running for `dir`, join it instead. |
| `isolagent up [flags] [dir]` | Start the same sandbox without a terminal or a first session, and return once sessions can be opened. It runs until `down`. Never asks ([Headless use](#headless-use-driving-isolagent-from-a-program)). |
| `isolagent exec [dir\|name] [-- cmd [args...]]` | A second terminal in a running sandbox: zsh, or `cmd`. With `--no-tty`, `cmd` runs on the caller's stdin, stdout and stderr, and its exit code is `exec`'s. `--name n` picks the sandbox, `--cwd path` and `--env K=V` set where and with what it runs. |
| `isolagent ps [--json]` | List running sandboxes: name, project, supervisor PID, uptime. `--json` adds the flavor, the shares, the published ports and the number of open sessions. |
| `isolagent top [--flavor name] [--interval d]` | Live view of running sandboxes: guest CPU (with a short history), memory, root disk, and egress requests allowed/denied since `top` started. A sandbox with a request just denied turns red. `↑`/`↓` select a sandbox; `e` shows its destinations (with why each was denied, including from before `top` started), `p` its processes by CPU (`s` sorts by memory); `q` quits. Piped, it prints one table. |
| `isolagent flavors [--json] [dir]` | List the flavors in `flavors_dir`, and the project's own: agent, whether the image is built or stale, model access. |
| `isolagent approve [--hash sha256] [dir]` | Approve a project's `.isolagent.toml` (and its flavor) by content hash, without a prompt. With no `--hash`: show what there is to approve, and its hash. |
| `isolagent down [dir\|name]` | Stop a sandbox. |
| `isolagent allow [dir\|name] <host>` | Let one running sandbox reach `host` (or `.domain`) until it stops, without touching the shared rules. |
| `isolagent allow --save [dir\|name] [<host>]` | Write the hosts allowed in a running sandbox into its project's `.isolagent.toml`, so the next start has them (after you approve the change). |
| `isolagent ports [dir\|name] [-p host:guest]... [--rm port]...` | Publish sandbox ports on the host's `127.0.0.1`, or stop publishing them (`--rm`); with neither, list them. Both take a range, `41000-41009`. |
| `isolagent logs [--console] [--prev] [-f] [dir\|name]` | Print a sandbox's supervisor log (sessions, errors, crash traces) or, with `--console`, its guest console (OOM kills, kernel panics). `--prev` is the run before the last start. |
| `isolagent egress-log [--summary] [dir\|name]` | Follow a sandbox's egress log, or summarize it by destination and verdict. |
| `isolagent build <flavor>` | Build a flavor's Dockerfile into `<data>/images/<flavor>.ext4`, without Docker. `<flavor>` is a flavor's name, found in `flavors_dir` like `--flavor` elsewhere, or its directory (a directory of that name in the current folder wins); the directory's name must be a valid flavor name. `build --project [dir]` builds the project's [own flavor](#a-flavor-in-the-project) from its approved content, without asking; `--name` for a sandbox started with one, whose approval counts. |
| `isolagent shell [--image file [dir]]` | An interactive shell in a throwaway VM: the bare builder initrd, or an image with `dir` as `/work`. |
| `isolagent prune` | Remove what crashed supervisors left behind (stale instance files, sockets, image clones, and on Linux VM socket directories). |
| `isolagent clean [-y] [--flavor name]` | Delete a flavor's image and agent state, including the agent login (default flavor claude-sandbox; asks first). In a project with [its own flavor](#a-flavor-in-the-project) and no `--flavor`: that project's image only, since its agent state is shared. Lists only what exists. |
| `isolagent --version` | The release it was built from (`git describe`: `v1.3.0`, or `v1.3.0-2-g0620447` after the tag; `-dirty` with uncommitted changes). Built with plain `go build`: `devel` and the commit. |

**`run` flags** (`up` takes the same ones, except `-c`, `-s` and `--shell`)

| Flag | Meaning |
|---|---|
| `--flavor name` | Which flavor in `flavors_dir`. Default `claude-sandbox`; with no `--flavor`, the one flavor that is built. |
| `-c` | Continue the newest agent session. |
| `-s <id>` | Resume the agent session with this id. |
| `--shell` | Start zsh instead of the agent. |
| `-p host:guest` | Publish a guest port on the host's `127.0.0.1` (repeatable; `-p 3000` means `3000:3000`, `-p 41000-41009` ten ports). |
| `--cpus N`, `--mem MiB` | VM size. Default: the flavor's `cpus` and `memory_mib`, else the config's, else 4 vCPUs and 4096 MiB. |
| `--image file` | Boot another image than `<data>/images/<flavor>.ext4`. |
| `--name n` | The sandbox's name, instead of `<flavor>-<folder name>`: lowercase letters, digits and single dashes. Two folders with the same name need it to run at once. |
| `--same-path` | Mount the project at its host path in the sandbox instead of `/work`; sessions start there. |
| `--share dir` | Share a host folder read-write, at the same path (repeatable). A flag only: a settings file can't, since a project's is the agent's to write. |
| `--read-only dir` | Share a host folder read-only, at the same path (repeatable): what `read_only` in a settings file does. |
| `--git-dir repo/.git` | Share a repository's `.git` read-write, at the same path (repeatable), for worktrees of it in a shared folder. |

**A sandbox's name** is `<flavor>-<folder name>` unless `--name` gives one. Two folders with the
same name (`~/a/app`, `~/b/app`) would get the same sandbox, so a second start from the other
folder is refused, with the folder the running one is for; give one of them a `--name`. With
`--name`, `[dir|name]` takes that name, and a command run in the project's folder still finds its
sandbox. A `--name` already running for another folder is refused the same way.

**Shares from flags** follow the rules of `read_only`: not `/`, not your whole home, not over the
image's system folders, not overlapping another share. Unlike `read_only` in a settings file, a
flag that can't be honoured stops the start instead of being skipped. A folder inside a read-write
share at the same path is already there (with `--same-path`, the project's own `.git`), and is only
noted. They apply when a sandbox starts: a `run` that joins a running one ignores them, and says so.

## How it works

```
 Host (isolagent supervisor, one per sandbox)                microVM (Linux, no NIC)
 ───────────────────────────────────────────                 ──────────────────────────────────────
 terminal  ◀── sessions (vsock 1026, framed pty) ──────────▶ agentd (PID 1) ─▶ the agent / zsh as the image user
 egress gate ◀─ "proxy" (vsock 1027) ◀──────────────────────  127.0.0.1:3128  ◀─ HTTP(S)_PROXY
 credential endpoint ◀─ "creds" (vsock 1027) ◀──────────────  127.0.0.1:8181  ◀─ GCE metadata / AWS creds
 Host localhost:<port> ◀─ "tunnel <port>" (vsock 1027) ◀────  127.0.0.1:<port> (configured ports only)
 127.0.0.1:<host> ── "<guest port>" (vsock 1028) ──────────▶ 127.0.0.1:<guest>  (published ports)
 control (vsock 1025, JSON lines): exec, tunnels, clock, docker
 virtio-fs: project → /work, agent state, a worktree's main .git
```

- **Boot.** Each start makes an instant copy-on-write clone (APFS on macOS; a reflink, or else a sparse copy, on Linux) of the flavor's ext4 image and boots it with
  the Kata Containers kernel and `init=/sbin/agentd`. The clone is deleted on exit, so the system is
  fresh every time; only `/work` and the agent state persist.
- **agentd** is a small Go program that runs as PID 1. It mounts the basics and brings up loopback.
  It runs sessions with a pty as the image's user (never root by accident), reaps orphans, opens
  the forwarders above, keeps the clock in step with the host (the VM pauses while the host sleeps),
  and starts rootless Docker.
- **The supervisor** is the first `isolagent run` for a project. It owns the VM, the egress gate
  and a control socket; later `run`/`exec`/`down`/`allow`/`ports` for the same project talk to it.
- **Image builds** boot a builder VM (Alpine initrd, with network only at build time: through NAT
  on macOS, through a proxy over vsock on Linux). It pulls the base image with go-containerregistry,
  merges the layers on the host, and runs each Dockerfile step in a chroot. The result is an ext4 disk with the image's `USER`, `ENV`,
  `WORKDIR`, `ENTRYPOINT` and `CMD` saved in `/etc/isolagent/image.json`.

## Security model

| Boundary | How |
|---|---|
| Agent ↔ host | A separate kernel in a hardware-virtualized VM. The host shares only the project folder, the flavor's agent state folder, (for git worktrees) the main repository's `.git`, and the folders you list in `read_only`, which the agent can't write. A few host files are copied in, owned by root and read-only for the agent (`CLAUDE.md`, settings, `.p10k.zsh`). |
| Network | No network card at runtime. Programs reach the internet only through the egress gate on the host: domain rules, HTTPS (`CONNECT`) only to port 443, plain HTTP only to port 80, no IP addresses. Every decision is logged with the rule that made it. |
| Host ports | The guest reaches only the host ports listed in `tunnel_ports`. Published ports listen on the host's `127.0.0.1` only. |
| Credentials | `GH_TOKEN`, `LINEAR_API_KEY`, `CURSOR_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, a Bedrock API key and the `[inject]` variables never enter the VM: the guest gets random placeholders per start. The gate decrypts only those credential hosts (for Bedrock, the region's two Bedrock hosts), with a per-install CA that is **name-constrained** to them, and swaps the real token in. All other HTTPS stays end to end. Cloud credentials (Vertex, AWS) are served on demand from the host, behind a required header. |
| Root | The agent runs as a non-root user with no `sudo`, so it can't change the managed policy in `/etc/claude-code` or the trust store. Sessions are accepted only from the host's vsock address, so a guest process can't open a root session. Docker inside is rootless: root in a container is not root in the VM. |
| Project files the agent can edit | `.isolagent.toml` is read once at start on the host, and used only after you approve that exact content. A flavor it names in the project is approved with it, and used from a copy on the host, so edits from inside change nothing until you approve them. A start is refused when `config.toml`, the sandbox's flavor from `flavors_dir` or its `kits/` is inside a folder the sandbox can write ([why](#a-config-of-its-own-isolagent_config)). |

What it doesn't protect against: anything the agent may legitimately do with the project folder and
the allowed domains (it can push to allowed GitHub repos with your token, for example). Choose your
allowlist and the repository's branch protection with that in mind.

**On Linux** the same boundaries hold, with different parts under them:

- The VM runs on KVM under Cloud Hypervisor, as your user, with no network card (not even for
  image builds, which use a proxy instead; see [Flavors and images](#flavors-and-images)).
  Cloud Hypervisor puts its own seccomp filters on its worker threads. It isn't otherwise jailed:
  no chroot or jailer, so a bug in it would run with your user's rights.
- The shared folders are served by `virtiofsd`, the host process that handles the guest's file
  requests. Each share has its own `virtiofsd`, run unprivileged with `--sandbox=namespace`: its
  own user, mount, pid and network namespaces with the shared folder as its root, under a seccomp
  filter, with a single uid mapped. A bug in it reaches the shared folder and nothing else of
  yours, and files the guest creates belong to your user. (On the Mac the equivalent file server
  is part of Apple's sandboxed VM process.)

## Egress: rules, log and runtime changes

**Rules** are the `allow` list in the flavor's `isolagent.toml`
([Settings](#settings-a-flavors-isolagenttoml-a-projects-isolagenttoml)):

```toml
allow = [
    "pypi.org",          # exactly this host
    ".github.com",       # the domain and all its subdomains
    "!gist.github.com",  # deny: wins over any allow, in any order
]
```

- **Live reload.** The file is checked on every request; an edit applies to the next one with no
  restart. A broken edit keeps the previous rules (and says so once); a deleted file, or one
  without `allow`, denies everything.
- **`isolagent allow <host>`** adds a rule to one running sandbox's gate only, until it stops.
  Deny rules still win. `isolagent allow --save` writes those rules into the project's
  `.isolagent.toml`, keeping its comments and layout; the next start shows the change for approval.
- **Per project:** `allow = [...]` in the project's own `.isolagent.toml`.

**The log** is per sandbox (`instances/<name>/egress.log`):

```
2026-10-11T15:43:05.123Z ALLOW CONNECT pypi.org:443 rule=pypi.org
2026-10-11T15:43:05.456Z DENY  CONNECT example.com:443 reason="no rule matches example.com"
```

`isolagent egress-log` follows it in color. `--summary` counts it by destination, verdict and rule:
the quickest way to find a blocked service and the domain to add.

## Credentials

Read on the host when a sandbox starts:

| What | From | In the sandbox |
|---|---|---|
| Git author | `$GIT_USER_NAME`/`$GIT_USER_EMAIL`, else `git config --global` | `GIT_AUTHOR_*`, `GIT_COMMITTER_*` |
| GitHub | `$GH_TOKEN`, else `gh auth token` | A placeholder `GH_TOKEN`; the gate injects the real one for `.github.com` (also inside git's Basic auth) |
| Linear | `$LINEAR_API_KEY`, else the keychain item `linear-api-key` (Linux: Secret Service; native Windows: Credential Manager; see below) | A placeholder; injected for `mcp.linear.app`, `api.linear.app` |
| Cursor API key (optional) | `$CURSOR_API_KEY`, else the keychain item `cursor-api-key` (Linux: Secret Service) | A placeholder; injected for `api2.cursor.sh` only. Without it, the Cursor CLI uses `cursor-agent login`, kept in the state dir |
| Your own tokens (optional) | `[inject]` in the config names the env var and its hosts; read from `$<VAR>`, else the keychain item named after it in lower case with dashes (`MY_API_KEY`: `my-api-key`; Linux: Secret Service) | A placeholder; injected for those hosts only. For a tool in the image with its own API: an agent plugin, an MCP server, an internal model proxy |
| Claude subscription token (optional) | `$CLAUDE_CODE_OAUTH_TOKEN` (from `claude setup-token`), else the keychain item `claude-code-oauth-token` (Linux: Secret Service) | A placeholder; injected for `api.anthropic.com` only. With it set, the gate decrypts and re-encrypts `api.anthropic.com` traffic on the host to add the token, as it does for GitHub; without it, that traffic stays end to end. Without it, Claude Code uses its own `/login`, kept in the state dir. Set on the host, it applies to every sandbox and replaces that `/login` |
| Anthropic API key (optional) | `$ANTHROPIC_API_KEY`, else the keychain item `anthropic-api-key` (Linux: Secret Service) | `ANTHROPIC_API_KEY` (plain); without it, Claude Code uses its own `/login` |
| Bedrock API key | Only with `[bedrock]` and no `account`: `$AWS_BEARER_TOKEN_BEDROCK`, else the keychain item `bedrock-api-key` (Linux: Secret Service) | A placeholder `AWS_BEARER_TOKEN_BEDROCK`; injected for `bedrock.<region>.amazonaws.com` and `bedrock-runtime.<region>.amazonaws.com` only (see [Amazon Bedrock](#amazon-bedrock)) |
| Vertex AI | `[vertex]` in the config + `gcloud` on the host | A GCE metadata emulation at `127.0.0.1:8181` (`GCE_METADATA_HOST`): Google's auth libraries take it for the real one and get an access token minted on the host with `gcloud auth application-default print-access-token`. No credentials file, and the refresh token never leaves the host. The token is renewed in the background every 30 minutes, since gcloud can take 10 s or more and the libraries wait 3 s at most. |
| AWS | `[aws]` in the config + `aws` on the host | `~/.aws/config` with a profile per account id and alias (the first account also as `default`), each with a `credential_process` helper that asks the host. Roles are assumed on demand with `aws sts assume-role` and cached until 5 minutes before expiry. |

**Keeping the keys in a keyring (Linux).** Where macOS has the keychain, Linux has the Secret Service
(GNOME Keyring, KWallet, KeePassXC), which isolagent reads with `secret-tool` from `libsecret`. The
items are the same five, plus one per `[inject]` variable (named after it in lower case with dashes), found by the attribute `service`; an environment variable still wins:

```sh
secret-tool store --label=isolagent-linear service linear-api-key       # asks for the key on stdin
secret-tool store --label=isolagent-cursor service cursor-api-key
secret-tool store --label=isolagent-claude service claude-code-oauth-token
secret-tool store --label=isolagent-anthropic service anthropic-api-key
secret-tool store --label=isolagent-bedrock service bedrock-api-key
```

Nothing is asked of the keyring if the variable is set, and a missing `secret-tool`, a locked
keyring you don't unlock, or a missing item just means "no key", with a note at start saying where
isolagent looked. On a headless machine without a session keyring, use the environment variables.

**Keeping the keys in the Credential Manager (native Windows).** On Windows (Hyper-V, not WSL2)
the same items are generic credentials in the Credential Manager, named like the Secret Service
items. isolagent reads them itself, since no program that comes with Windows prints a stored
password. `cmdkey` adds them; with `/pass` and no value it asks for the key, so it stays out of
your shell history:

```bat
cmdkey /generic:linear-api-key /user:isolagent /pass
cmdkey /generic:cursor-api-key /user:isolagent /pass
cmdkey /generic:claude-code-oauth-token /user:isolagent /pass
cmdkey /generic:anthropic-api-key /user:isolagent /pass
cmdkey /generic:bedrock-api-key /user:isolagent /pass
```

The user name isn't used. As elsewhere, an environment variable wins, and a missing credential
just means "no key", with a note.

When a token can be injected, the sandbox trusts the isolagent CA: it's added to Debian's trust
store, and `NODE_EXTRA_CA_CERTS` and `REQUESTS_CA_BUNDLE` are set. The CA's key never leaves
`~/Library/Application Support/isolagent/ca/` (mode 0600). An injected token with characters a
token can't have (quotes, spaces, a line break: usually a paste gone wrong) is skipped, with a note
at start naming its variable.

**The Cursor key protects less than it seems.** The Cursor CLI sends `CURSOR_API_KEY` only once,
to `api2.cursor.sh/auth/exchange_user_api_key`, and gets back a session token and a refresh token.
Those are real, live in the guest, and are saved to `auth.json` in the state folder, just as after
`cursor-agent login`. The gate keeps the long-lived API key out of the VM, but not the session. The
Cursor CLI's models always go through Cursor's backend: `[vertex]` and `[bedrock]` don't apply to it.

**Vertex and AWS are checked at start.** `run` fetches a Google token and assumes the role in the
first account before the agent starts; a missing or expired login on the host is reported then,
with the command to run (`gcloud auth application-default login`, `aws sso login --profile …`).
The sandbox starts anyway, and since every request asks the host again, logging in fixes it with no
restart. A failure later (say, an SSO session that expires mid-run) reaches the tool as its usual
credential error, carrying the host's reason.

The allowlist needs the endpoints themselves: `aiplatform.googleapis.com` (or the regional
`<region>-aiplatform.googleapis.com`) for Vertex, and the AWS endpoints you use, such as
`.us-east-1.amazonaws.com` plus `sts.amazonaws.com`. Nothing else: the guest never talks to
`oauth2.googleapis.com` or an identity provider, since the host does that. `[bedrock]` adds its two
hosts itself.

### Secret managers

To keep a secret only in a secret manager, with no keychain copy and nothing exported in your
shell, tell isolagent the command that reads it, in `config.toml`:

```toml
[secrets]
GH_TOKEN                 = { ref = "op://Work/GitHub/token" }        # 1Password: op read
LINEAR_API_KEY           = { command = ["op", "read", "op://Work/Linear/api-key"] }
AWS_BEARER_TOKEN_BEDROCK = { command = ["vault", "kv", "get", "-field=key", "secret/bedrock"] }
CURSOR_API_KEY           = { command = ["bw", "get", "password", "cursor-api-key"] }
```

- **Any manager with a CLI works:** `op`, `bw`, `vault`, `aws secretsmanager get-secret-value`,
  `doppler secrets get --plain`, `pass`, `gopass`. isolagent depends on none of them. Install the
  one you use and log in to it on the host. `ref` is a shorthand for 1Password only.
- **What it replaces:** a configured command wins over the env var and the keychain or `gh`.
  Secrets without one are read as before.
- **When it runs:** at every sandbox start, on the host, without a shell. A rotated or revoked
  secret applies at the next start.
- **The value gets no special path:** it's injected as a placeholder like any other, so
  `GH_TOKEN`, `LINEAR_API_KEY`, `CURSOR_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, the Bedrock key and the `[inject]` variables never enter the VM.
  `ANTHROPIC_API_KEY` stays plain, as before.
- **When the command fails** (the CLI is missing, the vault is locked, 30 seconds pass, or it
  prints nothing), the sandbox starts without that secret, with a note. There's no fallback to
  the keychain: its copy might be the stale one you moved away from. The note never shows the
  command's output, which could hold the secret, so run the command yourself to see why. It names
  only the program, since arguments can hold a token too, except for a 1Password read, whose
  `op://` ref it shows in full: a ref is a path, not a secret.
- **No terminal:** the command gets no input, so a CLI that would ask for a password in the
  terminal fails instead. 1Password's desktop app integration asks with Touch ID, which works.
  Bitwarden needs `BW_SESSION` in the environment you run isolagent from.
- **macOS and 1Password:** the terminal you run isolagent from needs macOS's permission to access
  other apps' data (System Settings → Privacy & Security → Full Disk Access, or "Allow" when macOS
  asks). Without it, `op` can't find the desktop app and says "You are not currently signed in",
  even with the app unlocked and "Integrate with 1Password CLI" on. `op vault list --debug` then
  shows `settings.json: operation not permitted`.
- **Only `config.toml` can declare these.** A command in a flavor's or project's settings would
  run on the host with your login, and the agent can edit a project's.

## Per-project model access

`config.toml` says how each provider is reached (`[bedrock]`, `[vertex]`) and which one sandboxes
use by default (`model_access`). A flavor's `isolagent.toml` or a project's `.isolagent.toml` can
pick another one, for example Bedrock for one project and your Claude subscription for the rest:

```toml
# ~/.config/isolagent/config.toml
model_access = "subscription"
[bedrock]
region = "eu-north-1"
```

```toml
# <project>/.isolagent.toml
model_access = "bedrock"
```

- **The project's file wins over the flavor's,** which wins over `config.toml`. The start says which
  one chose: `model access: bedrock (from .isolagent.toml)`.
- **It's a choice only.** Regions, accounts, keys and the GCP project stay in `config.toml`, so a
  project can't send your credentials anywhere new. Naming a provider `config.toml` doesn't
  configure stops the start.
- **It's approved with the project file,** since it decides which of your accounts the agent uses:
  `vertex` gives the sandbox your gcloud token, `bedrock` uses your AWS account.
- **Without `model_access`,** a configured `[bedrock]` or `[vertex]` is everyone's default, as before.
- **Models can follow the project.** A flavor's or project's file can hold `[bedrock.models]` (the
  same keys as in `config.toml`). Each one set replaces `config.toml`'s, the project's over the
  flavor's; the rest stay. A `[bedrock]` key other than `models` is an error there.

## Amazon Bedrock

With `[bedrock]` in the config, the agent uses Claude on Amazon Bedrock instead of its own login.
isolagent sets the provider, region and models, and allows `bedrock.<region>.amazonaws.com` (the
inference profiles, listed at start) and `bedrock-runtime.<region>.amazonaws.com` (the models) for
that sandbox, logged as `POLICY … added by [bedrock]`. By default every sandbox uses it; to use it
for some projects only, see [Per-project model access](#per-project-model-access).

```toml
[bedrock]
region  = "eu-north-1"
# account = "prod"                          # role mode: an [aws] account; without it, an API key

[bedrock.models]
start  = "opus"                             # the slot (opus, sonnet, haiku) or id the agent starts on
opus   = "eu.anthropic.claude-opus-5-5"     # what each slot means on Bedrock: inference profile ids
sonnet = "eu.anthropic.claude-sonnet-4-6"
haiku  = "eu.anthropic.claude-haiku-5-5"    # Claude Code's background work (unset: sonnet), opencode's small model
# opencode = "us.openai.gpt-6.1-sol"        # opencode's main model when it differs (it runs any Bedrock model)
```

**Why slots.** Claude Code works with three models at once: the one you start on, and `haiku`
for background work such as summaries, whatever you start on. On Bedrock that needs `haiku` to have
an id: without one, Claude Code runs background work on `sonnet`, since Haiku may not be enabled
in every account or region. On Anthropic's API and Vertex its
defaults for the three always exist; on Bedrock they're inference profiles whose ids differ per
region and account, so each slot gets an explicit id here. opencode has one model and one small
model: `start` (or `opencode`) resolved through the slots, and `haiku`.

**Two ways to authenticate:**

| | API key (no `account`) | Role (`account = "<[aws] account>"`) |
|---|---|---|
| Needs | A Bedrock API key: `$AWS_BEARER_TOKEN_BEDROCK`, or the keychain item `bedrock-api-key` (`security add-generic-password -s bedrock-api-key -a "$USER" -w '<key>'` on macOS, `secret-tool store --label=isolagent-bedrock service bedrock-api-key` on Linux) | `[aws]` with that account, and a role you can assume that has the Bedrock permissions |
| In the VM | A placeholder. The gate adds the real key on the host, for the two Bedrock hosts only | Short-lived role credentials, through the `[aws]` profile (`AWS_PROFILE`). SigV4 signs with the secret, so it can't be added on the way |

**Model ids.** Newer Claude models on Bedrock can only be called through an inference profile, whose
id has a prefix: `eu.` for `eu-*` regions, `us.`, `apac.`, or `global.` for any region. A bare
`anthropic.claude-…` id fails. List what your account can use:

```sh
aws bedrock list-inference-profiles --region eu-north-1 --query "inferenceProfileSummaries[].inferenceProfileId"
```

`start` picks what the agent starts on; `opus`, `sonnet` and `haiku` say what the slots mean.
Without `start`, Claude Code starts on `opus`, which without an id is its own default Opus, billed
at the Opus rate. A model your account can't use fails with `AccessDeniedException`; enabling it
(model access, and the use-case form for the first Anthropic model) is done in the Bedrock console.

**Permissions.** From Claude Code's Bedrock docs: `bedrock:InvokeModel`,
`bedrock:InvokeModelWithResponseStream`, `bedrock:ListInferenceProfiles` and
`bedrock:GetInferenceProfile` on `inference-profile/*`, `application-inference-profile/*` and
`foundation-model/*`, plus `aws-marketplace:ViewSubscriptions` and `aws-marketplace:Subscribe` for
the first call to a model. For role mode with IAM Identity Center: a permission-set role
(`AWSReservedSSO_…`) can't be assumed, so create a role with just these permissions that your SSO
role may assume, and put its name in `[aws] role_name`.

**What isolagent sets.** Claude Code gets `CLAUDE_CODE_USE_BEDROCK=1`, `AWS_REGION`, `AWS_PROFILE`
(role mode), `ANTHROPIC_MODEL` and `ANTHROPIC_DEFAULT_{OPUS,SONNET,HAIKU}_MODEL`, and
`CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1`: no update checks, telemetry or error reports, so a
Bedrock sandbox makes no connections to Anthropic or Datadog at all. There's no login prompt;
`/status` shows the provider and region. opencode gets `AWS_REGION`, `AWS_PROFILE` and
`OPENCODE_CONFIG_CONTENT`, which makes Bedrock its only provider, sets its model (`models.opencode`
when set, else `models.start`; a slot name becomes that slot's id; without one, `/models` picks)
and turns off its update check. `models.opencode` exists because opencode can run any Bedrock
model, an OpenAI one included, while Claude Code only runs Claude. opencode can't use an
application inference profile ARN as a pin.

## Host ports: tunnels and publishing

**Tunnels (guest → host).** Ports in `tunnel_ports` (default `55432 63799 44443 8080`, typically SSM
port forwards to databases and caches) are reachable inside the sandbox as `localhost:<port>` or
`proxy:<port>`. No other host port is reachable.

**Publishing (host → guest).** Makes a server in the sandbox reachable from your browser:

```sh
isolagent run -p 3000                          # at start
isolagent ports -p 3000                        # or later, on the running sandbox
isolagent ports                                # list: 127.0.0.1:3000 -> sandbox port 3000
```

```sh
isolagent ports -p 41000-41009                 # a range, the same ports on both sides
isolagent ports -p 8000-8009:3000-3009         # or onto another range of the same length
isolagent ports --rm 3000                      # stop publishing a host port, or a range
```

Published ports listen on `127.0.0.1` only; there's no option to open them to your network. They
close when the sandbox stops, or with `--rm` (connections already open stay until they end). A host port that's already in use is reported, and the sandbox still
starts. A host port in `tunnel_ports` is refused: every sandbox can tunnel to it, so publishing it
would hand this sandbox's server to the others. Publish on another host port (`-p 3001:8080`).

### Editors over SSH: Cursor, VS Code, Copilot

The **Cursor IDE**, **VS Code** and **GitHub Copilot** in VS Code reach the sandbox by Remote-SSH
into `cursor-sandbox`. There is no `copilot-…` flavor. The terminal, file edits and tool commands
run in the VM. Model requests do not: the editor on the host sends them, including any file
contents it attaches, to Cursor or GitHub/Microsoft. The gate cannot log or block that traffic,
and `[vertex]` / `[bedrock]` do not apply. The Cursor CLI in this same sandbox is stricter,
because every connection it opens is allow-listed and logged. Copilot's tools in the sandbox are
not yet checked end to end.

The `cursor-sandbox` example runs an `sshd`, so a desktop editor's Remote-SSH can work inside the
sandbox: its terminal, its agent's commands and its file edits run in the VM, as the non-root user
and under the egress policy. Checked on macOS on 2026-10-30 with Cursor and VS Code 1.129.

1. **Trust your SSH key.** Add your public key to the flavor's `authorized_keys`, in your copy of
   the flavor (not the repository's example):

   ```sh
   cat ~/.ssh/id_ed25519.pub >> ~/isolagent-flavors/cursor-sandbox/authorized_keys
   ```

   No key yet? `ssh-keygen -t ed25519` makes one. Only the public half (`.pub`) goes into the
   flavor; the private key stays on your machine. Leave the file without a key, and `sshd` doesn't
   start.
2. **Allow the editor's download.** Uncomment its hosts in the flavor's `isolagent.toml`
   (`downloads.cursor.com` for Cursor).
3. **Build:** `isolagent build cursor-sandbox`. The build copies
   `authorized_keys` into the image and makes the sandbox's own SSH host key, so changing either
   means building again.
4. **Start the sandbox with the port published:** `isolagent run --flavor cursor-sandbox -p 2222`
   (or add `--shell`). The sandbox lives as long as that terminal session does.
5. **Connect:** in the editor, "Remote-SSH: Connect to Host…", type `cursor@127.0.0.1:2222`, accept
   the host key, and open `/work`. VS Code may ask which SSH config file to save the host in; the
   first one (`~/.ssh/config`) is fine.

The editor uses your usual SSH setup: your default key or ssh-agent. For a key with another name,
add a host to `~/.ssh/config` and connect to `isolagent` instead:

```
Host isolagent
  HostName 127.0.0.1
  Port 2222
  User cursor
  IdentityFile ~/.ssh/my_other_key
  ForwardAgent no
```

**Keep the editor from reaching back into your Mac.** A Remote-SSH session is a channel from the
sandbox to your host, and two of its defaults widen it:

- **SSH agent forwarding.** With it, anything in the sandbox can use your host's SSH keys for as
  long as the editor is connected: push to your repositories, log in to your servers. Connect
  through a host entry with `ForwardAgent no` (above) rather than `cursor@127.0.0.1:2222`, so a
  `ForwardAgent yes` under `Host *` doesn't apply, and in VS Code also set
  `"remote.SSH.enableAgentForwarding": false`, which is on by default. Setting it in the sandbox's
  `sshd_config` isn't enough: `sshd` runs as the same user as the agent, which can restart it.
- **Automatic port forwarding.** The editor forwards ports that programs in the sandbox listen on
  to your host's `127.0.0.1`, without asking. Set `"remote.autoForwardPorts": false` in the
  editor's user settings, and forward a port by hand when you want one.

Neither setting has been checked in Cursor yet; it's a fork of VS Code and should read the same names, but its Remote-SSH extension is
its own, so check after an update that agent forwarding is still off: `ssh-add -l` in the
sandbox's terminal should fail.

After a rebuild, SSH warns that the host key changed (the build made a new one). Forget the old one
with `ssh-keygen -R "[127.0.0.1]:2222"` and connect again.

How it fits together:

- `sshd` runs as the image user on the guest's `127.0.0.1:2222`, and `-p` publishes it on the
  host's `127.0.0.1` only. Password logins are off. The host key is made at build time, so it
  changes only when the image is rebuilt (expect a host-key warning then).
- An SSH session doesn't get the agent's environment, so the entrypoint hands it to `sshd`
  (`~/.ssh/environment`): the proxy, the CA and the placeholders, as in `exec`.
- The editor's server goes to `~/.cursor-server` or `~/.vscode-server`, which point into the
  state folder: it's downloaded on the first connect and after an editor update, not at every
  start. After a sandbox restart, both editors reconnected with no download.
- Cursor's server download is one host (`downloads.cursor.com`); VS Code's is three. VS Code's
  telemetry (`mobile.events.data.microsoft.com`) and a probe of `169.254.169.254` are denied, harmlessly.

**What the sandbox doesn't cover.** The editor's model traffic, and the file contents it sends as
context, go from the editor on your host to Cursor (or GitHub/Microsoft) under your subscription.
The gate never sees them, and `[vertex]`/`[bedrock]` don't apply. Only tool execution is isolated,
so this is a weaker guarantee than an agent CLI in the sandbox, whose traffic all passes the gate.
A git write policy in an agent's managed settings doesn't reach the editor either; it would have to
be re-expressed in the editor's own settings.

Not yet checked: sessions of many hours through the port forwarder, and VS Code's own agent
(Copilot) running tools in the sandbox.

### The Cursor IDE in the sandbox

The `cursor-desktop` example runs the whole Cursor IDE in the VM and shows it over VNC, so its model
traffic and the file context it sends pass the egress gate too: what Remote-SSH can't cover. The
price is a remote screen: software rendering and some lag. Checked on macOS on 2026-12-01 with
Cursor 3.32 and macOS Screen Sharing, and on Linux x86_64 (Omarchy, TigerVNC) the same day.

1. **Build:** `isolagent build cursor-desktop` (a few minutes).
2. **Start** in the project: `isolagent run --flavor cursor-desktop --shell -p 5901`. It prints a
   VNC password, new at every start; if you can't find it, `isolagent ps` gives the sandbox's name
   and `isolagent exec <name> -- cat /home/cursor/.vnc/password` prints it. The sandbox lives as
   long as that terminal session does.
3. **Connect:** on macOS `open vnc://127.0.0.1:5901` (Screen Sharing is built into macOS; nothing
   to install); on Linux a VNC viewer, e.g. TigerVNC's `vncviewer 127.0.0.1:5901`. Type the password.
4. **Log in:** the sandbox has no browser, so the login link Cursor opens is shown in a window on
   the VNC screen, put on the clipboard and printed on that terminal: open it in your host's
   browser and log in there, and Cursor picks the login up. Clicking Log In again makes a new link
   and only the newest works; `isolagent exec <name> -- tail -1 /home/cursor/.vnc/opened-urls`
   prints it. It's kept in the flavor's state folder, so later starts and other projects
   are already logged in.

How it fits together:

- TigerVNC's `Xvnc` serves the display on the guest's `127.0.0.1:5901`, and `-p` publishes it on the
  host's `127.0.0.1` only. The screen is 2560×1600 and Cursor draws at twice the scale, so it stays
  sharp on a Retina display; change both in `entrypoint.sh` for another size.
- Cursor's settings, extensions and login go to the state folder (`~/.config/Cursor` points there),
  with secrets stored without a keyring (`--password-store=basic`). A keyring in the VM would
  protect nothing from the agent, which runs as the same user; on the host, the state folder holds
  the login as the Cursor CLI flavor's does.
- The clipboard is shared with the Mac over VNC, in both directions, when Screen Sharing's shared
  clipboard is on (Edit menu). The login link reaching the Mac's clipboard is checked only inside
  the sandbox so far.
- Cursor opens in its Agents window (`cursor --glass` in `entrypoint.sh`); the **IDE** button
  switches to the editor. Drop `--glass` to start in the editor instead.
- Cursor's own Chromium sandbox stays on.

Limits: the state folder is per flavor, so two `cursor-desktop` sandboxes running at once share one
Cursor profile; run one at a time. Cursor is updated by rebuilding the image, which installs the newest `.deb`.

## Docker inside the sandbox

A flavor whose image includes Docker CE with the rootless extras (see [Writing a flavor](#writing-a-flavor))
gets a **rootless** daemon, started by agentd as the agent user, and sessions get `DOCKER_HOST`, so
`docker`, `docker compose`, `docker build` and testcontainers work:

- Image pulls, and network access from containers and builds, go through the same egress gate,
  so Docker Hub and whatever a build fetches (`deb.debian.org`, `dl-cdn.alpinelinux.org`, …) must be
  in the flavor's `allow` list.
- Containers get **no credentials**. Their traffic takes a second proxy port that the gate never
  decrypts, so a container reaches `github.com` with end-to-end TLS (it doesn't trust isolagent's
  CA) but without your token: a private repository can't be cloned inside a `docker build`.
- Root inside a container is not root in the VM; containers can't change what the agent can't.
- **No `--memory`/`--cpus` limits:** rootless Docker manages cgroups only through systemd, which the
  VM doesn't run. **Pulled images don't survive a restart:** the disk is fresh each time.
- The daemon's log: `/run/user/<uid>/dockerd.log` inside the sandbox.

## Headless use: driving isolagent from a program

Everything above assumes a person in a terminal. A program (a local server that runs many agent
processes, a CI job) uses three commands instead: `up` starts a sandbox and returns, `exec --no-tty`
runs a command in it on plain pipes, `down` stops it.

```sh
isolagent up --name myproject --same-path --share ~/worktrees/myproject \
    --git-dir ~/git/myproject/.git --read-only ~/git/plugin --json ~/git/myproject
isolagent exec --name myproject --no-tty --cwd ~/git/myproject --env PORT=41000 \
    -- claude --output-format stream-json --input-format stream-json
isolagent down myproject
```

**`isolagent up`** does what `run` does up to the first session: the image clone, the VM, the
shares, the egress gate, credentials, setup commands. Then it returns, with exit code 0, once
sessions can be opened.

- **Progress** is plain lines on stderr. **`--json`** prints one object on stdout: `name`, `flavor`,
  `workdir`, `guest_workdir` (`/work`, or the same path), `pid` (the supervisor's), `state_dir` (the
  flavor's state folder on the host), `instance_dir` (the sandbox's own: its logs), `cpus` and
  `memory_mib` (the VM's size; left out for a sandbox an older isolagent started) and `already_running`.
- **The VM's size** is `--cpus` and `--mem`, else the flavor's `cpus` and `memory_mib`, else the
  config's. Several agents with their dev servers in one sandbox need more than the default 4096
  MiB: a sandbox that runs out of memory gets slow before anything fails. The size is fixed for as
  long as the sandbox runs, so for one that's up already the object has the running VM's size,
  whatever this `up` asked for, and `up` says on stderr that `--cpus` and `--mem` were ignored.
- **The supervisor is detached**: a process of its own, in its own session, with no terminal. The
  caller may exit or be killed; the sandbox runs until `isolagent down`, `--idle-timeout`, or a
  SIGTERM to the supervisor (it then shuts the VM down as `down` does).
- **Already running**: `up` succeeds and reports it (`already_running`), and opens nothing. An `up`
  that arrives while another is still starting the same sandbox waits for it. Start-time flags
  (shares, `--idle-timeout`, `--no-project-file`) don't change a running sandbox; `up` says so on
  stderr.
- **The image's `ENTRYPOINT` runs once**, with `true` as its command, as the last step of the start;
  if it fails, so does `up`. No session started later runs it. In the example flavors it's what
  copies your `CLAUDE.md` and settings where the agent reads them.
- **`--idle-timeout 30m`** stops the sandbox after that long with no open sessions.
- **It never asks.** What a person would be asked is an exit code:

| Exit code | Meaning | What to do |
|---|---|---|
| 0 | Sessions can be opened | |
| 1 | The start failed; the reason is on stderr (and in `error` with `--json`) | |
| 2 | Bad flags | |
| 3 | The project's `.isolagent.toml`, or its flavor, isn't approved in this content | `isolagent approve --hash <hash> <dir>`, or `up --no-project-file` |
| 4 | The image doesn't exist, or a project flavor's was built from other content | `isolagent build <flavor>`, or `isolagent build --project <dir>` |

With `--json`, a failure prints `{"error": …}` on stdout; for 3 with `approval` (`file`, `hash`,
`diff` against the copy last approved for this sandbox, and `flavor` and `flavor_diff` when the
project has its own flavor), for 4 with `image` (`image`, `flavor`, `stale`, `project`).

**Approval without a prompt.** `isolagent approve --hash <sha256> [dir]` records the approval if
the project file (and its flavor) still has that hash; if it changed in the meantime, nothing is
approved, and what it is now is shown. It's a command on the host: nothing in the sandbox can reach
it, or the folder it writes to. `isolagent approve [dir]` without `--hash` shows the content and its
hash (`--json` for the same object `up` gives), and exits 3 while it isn't approved.

An approval made with `approve` is of the *content*, not of one sandbox: several folders with their
own sandboxes (the worktrees of one repository, each started under its own `--name`) can carry the
same project file, and it's reviewed once. Keep that in mind for relative paths in `read_only` and
for `setup`, which mean something else in another folder. An answer given at `run`'s prompt still
counts for that one sandbox only. `up --no-project-file` starts without the file, like answering no;
a project with its own flavor then gets `--flavor`'s, or `claude-sandbox`.

**`isolagent exec --no-tty -- cmd [args...]`** runs a command in a running sandbox for a program
to talk to:

- **No terminal anywhere.** stdin, stdout and stderr are the caller's; the process in the sandbox
  gets pipes.
- **stdout is the process's stdout and nothing else**, byte for byte. Its stderr arrives on stderr,
  as do isolagent's own messages (prefixed `isolagent:`).
- **End of input** on stdin closes the process's stdin.
- **The exit code is the process's.** `125` means isolagent failed, not the command: a usage
  error, no such sandbox, the command wasn't found, the session broke off. A process killed by a signal gives
  `128 + signal`.
- **SIGTERM, SIGINT and SIGHUP** to `exec` end the session: the process's group gets SIGHUP, then
  SIGKILL two seconds later, and `exec` exits with `128 + signal`.
- **`--cwd path`** is where it runs (default: the project's folder). **`--env K=V`** (repeatable)
  adds to its environment; names isolagent sets for every session are refused (the proxy
  variables, CA paths, credential placeholders, `DOCKER_HOST`, the flavor's own).
- It runs as the image's user, without the entrypoint, like every session after the first.
- **`--name n`** names the sandbox exactly; `[dir|name]` works as for the other commands.

Sessions are independent connections: any number run side by side through one supervisor, each
with its own streams. Frames carry at most 1 MiB, so there's no limit on what a session sends in
total.

An image built before `exec --no-tty` existed has an agentd that would merge stderr into stdout.
isolagent refuses that instead of handing a parser a mixed stream: `up` warns at start, and `exec
--no-tty` fails with 125 and "rebuild the image". Rebuild with `isolagent build`, then start the
sandbox again.

**`isolagent ps --json`** is an array of the running sandboxes: `name`, `flavor`, `workdir`,
`guest_workdir`, `shares` (`host`, `guest`, `read_only`), `pid`, `started`, `cpus`, `memory_mib`,
`ports` (`host`, `guest`) and `sessions`, the number open now (`null` for a sandbox started by an older isolagent).
**`isolagent flavors --json [dir]`** is an array of the flavors in `flavors_dir`, then the project's
own: `name`, `agent`, `dir`, `project`, `image`, `image_built`, `image_stale`, `model_access`, and
`cpus` and `memory_mib`, the size a start without `--cpus` and `--mem` gets (left out when the
flavor's `isolagent.toml` can't be read). An
image is stale when a file in the flavor folder other than `isolagent.toml` is newer than it; a
project flavor's, when it was built from other content.

## Configuration: which file holds what

isolagent reads three files. Each answers a different question, and no key appears in more than
one of them. In every file an unknown key is an error, so a typo can't be silently ignored.

| File | Question it answers | Scope | Read |
|---|---|---|---|
| `~/.config/isolagent/config.toml` | *Who am I and what is this machine?* Your accounts and model access, paths on this host, VM size, the host ports a sandbox may reach. | Every sandbox on this host | At start |
| `<flavor>/isolagent.toml` | *What does this image need to work?* Its egress rules, extra host ports, setup commands. Travels with the Dockerfile. | Every sandbox of that flavor, on any host | At start; `allow` re-read on change |
| `<project>/.isolagent.toml` | *What does this repository need on top?* The same keys as the flavor file, added for one project. | That project's sandbox | At start, after you approve it |

Rule of thumb: credentials, accounts and anything about your Mac go in `config.toml`; anything
that follows from what the Dockerfile installs goes in the flavor's `isolagent.toml`; anything
only one repository needs goes in its `.isolagent.toml`. A colleague who copies your flavors writes
their own `config.toml` and changes nothing in the flavors.

### `config.toml`: every key

**Top level**

| Key | Default | Meaning |
|---|---|---|
| `flavors_dir` | required | Directory holding the flavor directories |
| `host_claude_dir` | `~/.claude` | Where `CLAUDE.md`, `settings.json` and `settings.local.json` are mirrored from |
| `p10k_file` | `~/.p10k.zsh` | Prompt theme mirrored into the agent's home |
| `cpus` | `4` | vCPUs per VM (at most 64). A flavor can set its own |
| `memory_mib` | `4096` | Memory per VM (at least 512). A flavor can set its own |
| `tunnel_ports` | `[55432, 63799, 44443, 8080]` | Host localhost ports reachable inside as `proxy:<port>`; not 3128, 3129 or 8181, which isolagent uses |
| `model_access` | the provider configured, else `subscription` | How sandboxes reach their model by default: `subscription` (the agent's own login), `bedrock` or `vertex`. Required when both `[bedrock]` and `[vertex]` are set. A flavor or project can pick another ([Per-project model access](#per-project-model-access)) |

**`[vertex]`**: Claude Code and opencode on Vertex AI, for the sandboxes whose model access is `vertex`.

| Key | Default | Meaning |
|---|---|---|
| `project_id` | required | GCP project with the Claude models |
| `region` | `global` | Vertex location |

**`[aws]`**: temporary role credentials per account ([Credentials](#credentials)).

| Key | Meaning |
|---|---|
| `profile` | Host profile used to run `assume-role`, typically an SSO profile |
| `region` | Region set in the sandbox |
| `role_name` | The role assumed, the same name in every account |
| `accounts` | Required. `"id:alias"` or `"id"`; the first is the sandbox's `default` profile |

**`[bedrock]`**: Claude on Amazon Bedrock ([Amazon Bedrock](#amazon-bedrock)), for the sandboxes whose model access is `bedrock`.

| Key | Meaning |
|---|---|
| `region` | Required; must look like an AWS region, since it becomes part of host names |
| `account` | An `[aws]` account id or alias for role mode. Omit for API-key mode (`$AWS_BEARER_TOKEN_BEDROCK`, else the keychain item `bedrock-api-key`) |
| `models.start` | What the agent starts on: a slot (`opus`, `sonnet`, `haiku`) or a model id. Unset: Claude Code's default |
| `models.opus`, `models.sonnet`, `models.haiku` | The inference profile id behind each slot; `haiku` is also opencode's small model |
| `models.opencode` | opencode's main model when it differs from `start`; a slot or an id |

**`[secrets]`**: where a host secret comes from instead of its env var or keychain item ([Secret managers](#secret-managers)). One key per secret: `GH_TOKEN`, `LINEAR_API_KEY`, `CURSOR_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`, `AWS_BEARER_TOKEN_BEDROCK`, or an `[inject]` name. <!-- gitleaks:allow (secret names, not values) -->

| Value | Meaning |
|---|---|
| `{ command = ["prog", "arg", …] }` | Run on the host, without a shell; its output is the value |
| `{ ref = "op://vault/item/field" }` | 1Password: the same as `command = ["op", "read", "<ref>"]` |

**`[inject]`**: more credentials the gate adds on the way out, one key per env var, for a tool in the image with its own API (an agent plugin, an MCP server, an internal model proxy). The sandbox gets a placeholder in that variable; a request to one of the hosts that carries it in `Authorization` gets the real value. Read from the env var, else the keychain item named after it in lower case with dashes (`MY_API_KEY`: `my-api-key`; Linux: Secret Service), else `[secrets]`. The hosts still need an `allow` rule in the flavor.

| Value | Meaning |
|---|---|
| `{ hosts = ["api.example.com", ".example.net"] }` | Exact names or `.domain` with subdomains: the hosts the token belongs to, and the only ones it's injected for |

### `isolagent.toml` and `.isolagent.toml`: every key

| Key | Meaning |
|---|---|
| `allow` | Egress rules: `"host"` exact, `".domain"` with subdomains, `"!host"` deny. In the flavor file this is the policy, re-read on every request; a missing file or key means nothing is reachable. In the project file, added for that project |
| `tunnel_ports` | Host ports added to the config's list |
| `setup` | Shell commands run as the image user in `/work` before the agent, in order; a flavor's run before a project's |
| `read_only` | Mac folders shared read-only, at the same path inside: absolute, `~/…`, or relative to the project |
| `flavor` | Project file only: the project's own flavor, a folder in the project ([A flavor in the project](#a-flavor-in-the-project)) |
| `model_access` | `subscription`, `bedrock` or `vertex`, one configured in `config.toml` ([Per-project model access](#per-project-model-access)) |
| `cpus`, `memory_mib` | Flavor file only, one of your flavors: the size of its VMs, in place of the config's. `--cpus` and `--mem` win over both, with the same limits. In a project's file, or its own flavor's, they stop the start: the agent can write those files |
| `kits` | Flavor file only, one of your flavors: kits from `kits/` next to it, built into its image in order ([Kits](#kits)) |
| `env` | Kit file only: `NAME=value` pairs the agent's sessions get ([Kits](#kits)) |
| `[bedrock.models]` | With Bedrock, the models (`start`, `opus`, `sonnet`, `haiku`, `opencode`), each set one over `config.toml`'s; the project's over the flavor's. Region and key can't be set here ([Per-project model access](#per-project-model-access)) |

Details and the approval rule: [Settings](#settings-a-flavors-isolagenttoml-a-projects-isolagenttoml).

### Fixed in code, not configurable

The keychain item names (`linear-api-key`, `cursor-api-key`, `claude-code-oauth-token`, `anthropic-api-key`, `bedrock-api-key`, and an `[inject]` variable's in lower case with dashes),
the secrets `[secrets]` can name, the 30-second limit for a `[secrets]` command,
the hosts the built-in credentials are injected into (`.github.com`, `mcp.linear.app`, `api.linear.app`,
`api2.cursor.sh`, `api.anthropic.com`, the two Bedrock hosts of the region; `[inject]` adds your own), the proxy and credential ports (3128, 3129, 8181), instance names
(unless `--name` gives one), and the paths under `~/Library/Application Support/isolagent`.

### `config.toml` example

```toml
flavors_dir     = "~/isolagent-flavors"                   # one directory per flavor (see Flavors and images)
host_claude_dir = "~/.claude"                             # CLAUDE.md + settings mirrored into the sandbox
p10k_file       = "~/.p10k.zsh"
cpus            = 4
memory_mib      = 4096
tunnel_ports    = [55432, 63799, 44443, 8080]             # host ports the sandbox may reach

[vertex]                    # Claude Code / opencode on Vertex AI; omit to use the agent's own login
project_id = "my-project"
region     = "global"

[bedrock]                   # Claude Code / opencode on Amazon Bedrock (see Amazon Bedrock); not with [vertex]
region  = "eu-north-1"      # required
# account = "prod"          # role credentials from [aws] instead of an API key

[bedrock.models]            # optional: the Bedrock ids behind Claude Code's three slots, and where to start
start  = "opus"
opus   = "eu.anthropic.claude-opus-5-5"
# sonnet, haiku = …; opencode = … for opencode on another model

[aws]                       # temporary credentials per account, assumed on the host
profile   = "default"       # the host profile used to assume the role (e.g. an SSO profile)
region    = "us-east-1"
role_name = "sandbox-readonly-role"
accounts  = ["111111111111:prod", "222222222222"]   # "id:alias" or "id"; the first is the default
```

## Settings: a flavor's `isolagent.toml`, a project's `.isolagent.toml`

The same keys at two levels, in a visible file for the flavor (it's the one you edit) and a
dotfile for the project (like other per-repository tool settings):

```toml
allow        = ["example.com", ".npmjs.org", "!gist.github.com"]   # egress rules
tunnel_ports = [5432]                                              # host ports the sandbox may reach, on top of the config's
setup        = ["npm ci", "make deps"]                             # run in /work as the agent user before the agent starts
read_only    = ["../shared-config", "~/git/data-repo"]             # Mac folders the agent can read but not change
```

**`<flavor>/isolagent.toml`** is the flavor's configuration: what every sandbox of that flavor
gets. Its `allow` list is the egress policy, re-read on every request, so an edit applies with no
restart. A flavor without the file, or without `allow`, can reach nothing. Its `tunnel_ports` and
`setup` apply to every project started with the flavor.

**`<project>/.isolagent.toml`** adds to that project's sandbox, on top of the flavor's: more egress
rules, more host ports, its own setup commands (run after the flavor's).

- Read **once, on the Mac, at start**. Edits from inside the sandbox have no effect while it runs.
- **You approve it before it's used.** The agent can edit this file, and a cloned repository can
  bring one. When the file is new or has changed since your last approval, `run` shows it and asks
  `Use it? [y/N]`. Your approval is stored as a hash outside the VM's reach. A no starts the sandbox
  without it. `up` never asks: see [Headless use](#headless-use-driving-isolagent-from-a-program)
  for `isolagent approve`.
- Setup commands run in order; the first failure is reported and the agent still starts.

**`read_only`** gives the agent context from outside its project: a related project, a data
repository, shared configuration. Each folder appears at **the same path** inside as on the Mac,
so paths in configs and docs still work, and reads see your local, uncommitted edits as you make
them. Writes fail with "Read-only file system"; the Mac side refuses them too.

- A path is absolute, `~/…`, or relative to the project (`../data`).
- The agent is told: the shared paths are in `$ISOLAGENT_READ_ONLY` (colon-separated), and the
  example claude and opencode entrypoints list them in a "Read-only folders" section at the end of
  `CLAUDE.md` / `AGENTS.md`, rewritten at every start. A flavor of your own needs the same lines in
  its entrypoint, and an image built before this needs a rebuild.
- Skipped with a note at start: a folder that doesn't exist on this Mac (a colleague's checkout
  you don't have), `/` or your whole home, one that overlaps another share, or one that would cover
  the image's system folders (`/usr`, `/etc`, …).
- Everything in the folder is readable by the agent, and from there could leave through any
  allowed host. Don't list folders holding keys or tokens, like `~/.ssh` or `~/.aws`.

## Flavors and images

A flavor is a directory in `flavors_dir`. **The start of its name, before the first `-`, picks the
agent;** the rest is yours. So you can have several flavors of one agent, say one per stack:

```
~/isolagent-flavors/
  claude-sandbox/     # Claude Code (the default flavor for run and clean)
  claude-python/      # Claude Code, with Python tools in its Dockerfile
  opencode-sandbox/   # opencode
  cursor-sandbox/     # the Cursor CLI (cursor-agent)
```

| Name starts with | Agent | User | Agent state in the VM |
|---|---|---|---|
| `claude` | Claude Code (`-c` → `--continue`, `-s` → `--resume`) | `claude` | `~/.claude-data` |
| `opencode` | opencode (`-c`, `-s`) | `opencode` | `~/.local/share/opencode` |
| `cursor` | Cursor CLI (`-c` → `--continue`, `-s` → `--resume`) | `cursor` | `~/.cursor` |

- Names use lowercase letters, digits and single dashes. `build` rejects any other name
  before it starts.
- Everything else follows the full name: the image (`<data>/images/claude-python.ext4`), the agent state
  on the host (`state/claude-python/`), and instance names (`claude-python-my-project`). So each
  flavor has its own login (`/login` once per flavor) and session history, and
  `clean --flavor claude-python` removes only that flavor. opencode's history is one SQLite file,
  which two running VMs can't share, so there each sandbox gets its own (see
  [Files on the host](#files-on-the-host)).
- Pick one with `--flavor`: `isolagent run --flavor claude-python`. Commands that look up a running
  sandbox (`exec`, `down`, `allow`, `ports`, `egress-log`) search every flavor in `flavors_dir`
  when `--flavor` is left out.

A flavor directory holds the `Dockerfile`, anything it `COPY`s, and its `isolagent.toml`.
The builder supports this Dockerfile subset:

- `FROM`, `RUN`, `COPY` (with `--chown`/`--chmod`), `ENV`, `ARG`, `USER`, `WORKDIR`, `ENTRYPOINT`, `CMD`;
- variable expansion as Docker does it.

Unsupported instructions are rejected before any VM boots. Images are built for `linux/arm64` on macOS and `linux/amd64` on Linux.
`build` needs network access from the builder VM, which runtime sandboxes never get. On the
Mac that is NAT. On Linux there is no network card (that would need root): `RUN` steps reach the
network through an HTTP proxy over vsock, with `HTTP_PROXY`/`HTTPS_PROXY` set, so only
proxy-aware tools (apt, apk, curl, pip, npm, git over HTTPS, ...) get out; raw TCP, SSH and DNS
lookups don't. The proxy dials from the host, so it refuses the host's own loopback and link-local
addresses (local services, a cloud host's metadata endpoint), which NAT doesn't give a Mac build
either.

### A flavor in the project

A project can carry its own flavor, so a fresh clone has the whole sandbox setup, versioned with
the code. Put a normal flavor folder in the repository and name it in `.isolagent.toml`:

```
my-project/
  .isolagent.toml            # flavor = ".isolagent/claude-dev"
  .isolagent/claude-dev/     # Dockerfile, entrypoint.sh, isolagent.toml, as in flavors_dir
```

- **`isolagent run`** in the project uses it instead of `claude-sandbox`. `--flavor` or `--image`
  still picks one of yours.
- **The folder's name picks the agent**, as in `flavors_dir` (`claude-…`, `opencode-…`, `cursor-…`).
- **Approved with the project file.** The first approval lists the flavor's files; review them,
  since the Dockerfile decides what's installed and its `isolagent.toml` what the sandbox reaches.
  Any change to a file in the folder asks again, showing a diff against what you last approved
  (as does a change to `.isolagent.toml`). Symlinks in the folder are refused.
- **Used from a copy.** At start, the folder is copied to the sandbox's instance folder on the
  host, and the build, the settings and the egress gate use that copy. The agent can edit the
  folder in `/work`, but that only shows up as a change at the next start, for you to approve.
- **Built when needed.** With no image yet, or a flavor changed since its image was built, `run`
  asks to build it (a few minutes, the same build as `isolagent build`). Declining a rebuild starts
  with the earlier image. The image is `<data>/images/<flavor>-<hash of the project path>.ext4`, so two
  projects can both have a `claude-dev`.
- **One login.** A project flavor uses the agent state (login, sessions) of `<agent>-sandbox`, e.g.
  `claude-sandbox`'s, so you log in once, not per project.

### Writing a flavor

What isolagent expects from a flavor's image; [Getting started](#getting-started) has the steps.

**What the image must provide.** isolagent relies on these; anything else is up to you.

| | `claude…` flavors | `opencode…` flavors | `cursor…` flavors |
|---|---|---|---|
| `USER` (non-root, no `sudo`) | `claude`, home `/home/claude` | `opencode`, home `/home/opencode` | `cursor`, home `/home/cursor` |
| Agent on `PATH` | `claude` | `opencode` | `cursor-agent` |
| Agent state kept in (shared from the host) | `/home/claude/.claude-data`, e.g. `ENV CLAUDE_CONFIG_DIR=/home/claude/.claude-data` | `/home/opencode/.local/share/opencode`; isolagent sets `OPENCODE_DB` to a per-sandbox file under it, so don't override it | `/home/cursor/.cursor`. The login goes to `~/.config/cursor/auth.json`, so link that to a subfolder of the state dir which the entrypoint creates (the example's `~/.cursor/config`): the CLI `chmod`s the folder, and the share's root refuses that |
| `zsh` installed | yes (`exec` and `--shell` run it) | yes | yes |

- **Any Linux base works; the examples use Debian.** The build gives the image's user your host
  uid with `usermod` and `groupmod`, and the CA for credentials is trusted with
  `update-ca-certificates`. On Alpine, install them and `zsh` yourself:
  `apk add --no-cache shadow zsh ca-certificates`.
- **`ENTRYPOINT` must end in `exec "$@"`.** `run` passes the agent command (`claude --continue`,
  …) as its arguments; `run --shell` passes nothing, so set `CMD ["zsh"]`. `exec` into a running
  sandbox skips the entrypoint.
- **Host files are dropped in, not installed.** At start isolagent copies `~/.claude/CLAUDE.md`,
  `settings.json` and `settings.local.json` to `~/.host-claude/` in the guest (opencode gets
  `CLAUDE.md` only, Cursor nothing: the Cursor CLI reads a project's `AGENTS.md` and `CLAUDE.md`
  itself), and `~/.p10k.zsh` to the user's home, all root-owned and read-only. If you
  want them used, the entrypoint must copy or merge them, e.g. into the agent's state dir or an
  `AGENTS.md`.
- **Optional, rootless Docker:** install Docker CE with its rootless extras (`dockerd-rootless.sh`),
  `uidmap`, `slirp4netns`, `iproute2` and `iptables`, and give the user subordinate id ranges in
  `/etc/subuid` and `/etc/subgid`; agentd then starts a daemon as the image's user. Without it,
  nothing starts.
- **Optional, a managed policy:** files in `/etc/claude-code/` (e.g. `managed-settings.json`,
  `CLAUDE.md`) are root-owned, so the agent can't change them.

### Kits

A kit is one tool plus the hosts it needs, written once and listed by any of your flavors, so Node
(or Go, terraform, …) isn't copied into every flavor's Dockerfile and allow list:

```
~/isolagent-flavors/
  kits/
    node/
      Dockerfile        # a fragment: RUN, COPY, ENV, ARG, WORKDIR, USER; no FROM, ENTRYPOINT or CMD
      isolagent.toml    # allow, tunnel_ports, setup, env
  claude-sandbox/
    isolagent.toml      # kits = ["node", "gh"]
```

```toml
# kits/node/isolagent.toml
allow        = [".npmjs.org", "nodejs.org"]
tunnel_ports = [9229]
setup        = ["node --version"]
env          = ["NODE_OPTIONS=--max-old-space-size=4096"]
```

- **Built after the flavor's Dockerfile**, in the listed order. Each kit starts as root, in the
  Dockerfile's working directory, and its `COPY` reads its own folder. Afterwards the Dockerfile's
  `USER`, `WORKDIR` and `ARG`s are back for the next kit and the finished image; a kit's `ENV`
  stays. `build` names the kit in each step (`==> Step 7/9: [node] RUN …`).
- **Its settings join the flavor's:** `allow` rules (a deny in the flavor or any kit wins),
  `tunnel_ports`, `setup` (the kits' run first, then the flavor's, then the project's), and `env`,
  which only a kit has: the agent's sessions get it, and isolagent's own env and the flavor's win
  on a clash.
- **What counts is what was built.** `build` records the kits next to the image
  (`<image>.kits.json`, plus their names and digests in `image.json`), and a sandbox gets the rules
  of those kits, not of an edit since. A changed kit, or a changed `kits` list, gives a warning at
  start to rebuild. The flavor's own `allow` stays live-reloaded; the kits' rules are fixed for the
  sandbox's life.
- **Only in your flavors.** A project's `.isolagent.toml` and a project's own flavor can't list
  kits: the agent can write those, and a project flavor's approved copy wouldn't cover the kits'
  files.
- **One VM, one user:** a kit's hosts are open to every program in the sandbox, not only its tool.
- Changing a kit means rebuilding each flavor that lists it. A kit can't be added to a running
  sandbox.

## Files on the host

`<data>` below is `~/Library/Application Support/isolagent/` on macOS, and
`$XDG_CONFIG_HOME/isolagent/` (by default `~/.config/isolagent/`) on Linux. `config.toml` is read
from `~/.config/isolagent/` on macOS, and from `<data>` on Linux, so there it follows
`XDG_CONFIG_HOME` too. On native Windows `<data>` is `%AppData%\isolagent\`, `config.toml` is
read from `%UserProfile%\.config\isolagent\`, control sockets are in `%TEMP%\isolagent\`, and
images are `.vhdx` files, each start booting a differencing disk next to the image.

| Path | What |
|---|---|
| `~/.config/isolagent/config.toml` | Configuration (another one with [`ISOLAGENT_CONFIG`](#a-config-of-its-own-isolagent_config)) |
| `<data>/state/<flavor>/` | Agent state shared into sandboxes (login, sessions, history) |
| `<data>/state/<flavor>/instances/<name>/opencode.db` | opencode flavors: each sandbox's own database (sessions, and logins made with `/connect`). SQLite can't be written by two VMs at once, so it isn't shared; a first start copies the flavor's older `opencode.db`, if there is one |
| `<data>/state/<flavor>/plugins/<name>/` | opencode flavors, with the example's entrypoint: a plugin checkout (`package.json` at its root) that opencode loads from there, its npm dependencies installed on first use. For a private plugin the image build can't fetch; `git pull` updates it, no rebuild. The agent user can write here, like the rest of its state |
| `<data>/instances/<name>/` | Per sandbox: `egress.log`, `instance.json` and the lock while running, `project-approved`, `flavor/` (the approved copy of a project flavor), and for debugging a crash: `supervisor.log` (every isolagent process on it: sessions starting and ending, control requests, signals, the VM's state, the Mac sleeping, the guest not answering, errors, Go panic traces) and `console.log` (the guest's serial console: agentd's sessions and clock resets, kernel messages such as OOM kills). Both are timestamped in UTC so they line up. Each start keeps the previous run's two as `*.prev.log` |
| `<data>/approved/<hash>` | Approvals made with `isolagent approve`: one file per approved content, named by its hash |
| `<data>/ca/` | The credential CA (`ca-key.pem` is 0600) |
| `/tmp/isolagent-<uid>/` | Control sockets of running sandboxes (short paths: macOS limits socket paths to 104 bytes) |
| `<data>/images/<flavor>-<hash>.ext4`, `.flavor` | A project flavor's image, and the digest of the flavor content it was built from |
| `<data>/images/<flavor>.ext4` | Built images; each start boots a clone next to it, removed on exit (APFS clone on macOS; a reflink on btrfs or xfs, else a sparse copy, on Linux) |
| `$TMPDIR/isolagent-<pid>.log` | `isolagent shell`'s guest console log, kept only when something failed |
| `$TMPDIR/isolagent-vm-<pid>-*/` | Linux only: a running VM's vsock and `virtiofsd` sockets, removed when it stops (a supervisor killed with SIGKILL leaves one behind; `isolagent prune` removes it once that process is gone) |

Instance names are `<flavor>-<project folder name>`, e.g. `claude-sandbox-my-project`, or what
`--name` gave.

### A config of its own: `ISOLAGENT_CONFIG`

`ISOLAGENT_CONFIG=<path to a config.toml>` runs isolagent with that config instead of yours, for
a setup kept apart from it: a program driving isolagent headless, a team's flavors kept in a
repository, a throwaway config for trying things.

```sh
export ISOLAGENT_CONFIG=~/git/my-tool/isolagent/config.toml
isolagent init          # writes that file, and the example flavors into flavors/ next to it
isolagent build "$(dirname "$ISOLAGENT_CONFIG")/flavors/claude-sandbox"
isolagent up            # ps, exec, down: only this config's sandboxes
```

- **Relative paths in that file are taken from its folder,** so a config in a repository can say
  `flavors_dir = "flavors"` and work in every checkout. Your own config still takes only absolute
  and `~/` paths.
- **Everything else is its own too:** images, agent state and logins, sandboxes, approvals and the
  credential CA live in `<data>/configs/<hash of the config's path>/isolagent/`, and its sandboxes'
  control sockets apart from yours. Two configs with a `claude-sandbox` never share an image or a
  login, and `ps`, `exec` and `down` see only the config's own sandboxes. The flip side: a config
  has its own agent login, and approves projects on its own.
- The same file named two ways (a relative path, a symlink) is two configs: name it the same way
  every time, best with an absolute path.
- **Keep the config and its `flavors_dir` outside the folders you run sandboxes on.** A sandbox
  can write its project and every `--share` and `--git-dir`. In a config there, the agent could
  add a `[secrets]` command, which isolagent runs on this machine at the next start; in a flavor
  there, it could widen its own `allow` list, which is re-read on every request. So a start is
  refused when the config, the sandbox's flavor folder or its `kits/` is inside a folder the
  sandbox can write, symlinks followed. To keep a flavor in the repository you work on, make it
  the project's [own flavor](#a-flavor-in-the-project): that is used from an approved copy.

## Development

```
src/                       Go module root (github.com/kipinasoftware/isolagent)
  cmd/isolagent/           the CLI and the per-sandbox supervisor
  cmd/vmexec, vmbench, mkinitrd   debugging, benchmarks, the builder initrd
  guest/agentd/            the in-guest agent (PID 1), Linux only
  internal/proto/          host↔guest wire protocol (control JSON lines, session frames)
  internal/vm/             VM lifecycle: Virtualization.framework (macOS), Cloud Hypervisor + virtiofsd (Linux)
  internal/image/          Dockerfile parser, registry pulls, the builder
  internal/instance/       per-sandbox plan, shares, registry, setup
  internal/egress/         the egress gate: policy, live reload, log, CA and credential injection
  internal/creds/          credential sources, GCE metadata and AWS endpoints
  internal/config/, flavor/  config.toml, isolagent.toml / .isolagent.toml, flavor definitions
examples/claude-sandbox/   a minimal flavor to copy into your flavors_dir
Makefile                   assets, builds, tests (run go via `go -C src`)
vz.entitlements            the virtualization entitlement for codesign (macOS)
```

```sh
make vmexec       # bin/vmexec: boots a VM and runs one command as root (debugging, guest tests)
make test         # unit tests for every package, on macOS or Linux (no VM needed)
make test-guest   # agentd's Linux-only tests, inside a real VM via vmexec
make bench        # VM start / exec latency and memory (vmbench; macOS only)
```

Every package has unit tests. Code that needs a real VM or the vz entitlement is kept thin and
checked end to end instead.

## Performance

Measured with `make bench` on an Apple Silicon Mac (bare initrd, 2 vCPU / 512 MiB per VM):

| Scenario | Start → agent ready, p50 / p95 | exec round trip, p50 | Host memory per VM |
|---|---|---|---|
| 1 VM | 120 ms / 131 ms | 0.17 ms | 127 MiB |
| 10 VMs in parallel | 307 ms / 391 ms | 0.41 ms | 123 MiB |
| 20 VMs in parallel | 620 ms / 752 ms | 0.42 ms | 123 MiB |

A full `run` into a ready agent takes a few seconds more: cloning the image, mounting shares,
starting the gate and Docker, and the agent's own start.

Linux hasn't been measured yet: `vmbench` is built for macOS only.

## Limitations and known gaps

- **macOS on Apple Silicon, and Linux on x86_64**, which includes [WSL2](#windows-wsl2) on
  Windows 11. No arm64 Linux.
- **Native Windows** ([Hyper-V](#windows-native-hyper-v)) is new: built from source only, with the
  guest kernel built in WSL. Checked on Windows Server 2025 (nested, on EC2) and Windows 11 Home
  (on hardware, unelevated). Not yet tried: Windows 11 Pro with the Hyper-V feature on, a machine
  where WSL was never installed, the classic console window, an agent logged in and at work,
  Vertex, AWS or Bedrock, or published ports. Shared folders cost about a millisecond per small
  file (see [Windows](#windows-native-hyper-v)).
- **Checked end to end on** a Mac (Apple Silicon), Arch Linux (btrfs, KVM), Ubuntu 24.04 and
  Fedora 44 (both in a VM with nested KVM; Fedora with SELinux enforcing and nothing changed for
  it): the image build of the example flavor, `run` with the shared folders,
  the egress rules, `exec`, `ps`, `down` and `prune`, and Claude Code's login and use as an agent.
  On Fedora, published ports (`run -p`) were checked too. Ubuntu and Fedora haven't been tried on
  hardware.
- **Project flavors** ([A flavor in the project](#a-flavor-in-the-project)): the build runs with
  `isolagent build`'s defaults: 4 CPUs, 4 GiB of memory and an 8 GiB disk.
- **Differences on Linux:**
  - Image builds reach the network only through the proxy, so only proxy-aware tools work during
    `RUN` (see [Flavors and images](#flavors-and-images)).
  - Linear and Anthropic keys come from environment variables only.
  - Cloud Hypervisor isn't jailed beyond its own seccomp filters (see the security model).
  - `virtiofsd` needs unprivileged user namespaces. Where they're restricted (Ubuntu 24.04 and
    later) it fails to start; the error carries its message and a hint, and
    [Ubuntu and AppArmor](#ubuntu-and-apparmor) has the fix.
  - If `virtiofsd` dies while a sandbox runs, the share starts returning I/O errors. isolagent
    prints a line naming the share and how `virtiofsd` ended, but doesn't restart it: stop the
    sandbox and start it again.
  - `vmbench` and `make bench` are macOS only.
- Verified end to end on macOS on 2026-10-12, not yet on Linux: Claude Code and opencode on
  Vertex AI, AWS role assumption by alias and id, the Linear MCP server with the injected key (from
  opencode), and tunnels to listeners on the host's localhost (an SSM port forward is one such listener; isolagent doesn't
  see the difference).
- Bedrock, verified on macOS on 2026-10-13 and 2026-10-14: Claude Code in API-key mode (the key
  injected on the host, a placeholder in the VM, no traffic to Anthropic), and role mode with the
  `[aws]` read-only role for both agents (Claude Code on an Anthropic inference profile, opencode on
  `us.openai.gpt-6.1-sol`, since opencode's provider takes any Converse model). Note that Anthropic
  models need the account's AWS Marketplace agreement, created on first use by an identity that may
  `aws-marketplace:Subscribe`, e.g. one message in the console playground as an admin; until then the
  role's calls fail with "Model access is denied".
- Decrypted credential connections speak HTTP/1.1 only, and a token rotated during a run is picked
  up at the next start.
- No container resource limits, and pulled container images are re-pulled after each restart.
- `--same-path` is a flag only; there's no `config.toml` key for it yet.
- A project flavor's image is named after the project's path, so each worktree of a repository
  builds its own, even from the same flavor content.
- `isolagent down` returns once the supervisor has the request, not when the VM is gone. An `up`
  for the same name right after it waits for the old one to finish.
- Image assets are pinned by version but not yet by checksum.
- Editors over SSH isolate only tool execution, not the editor's model traffic: see
  [Editors over SSH](#editors-over-ssh-cursor-vs-code-copilot).

## Maintainer and license

isolagent is maintained by Kipinä Software. Core maintainer: Erkka Korpi (erkka.korpi@kipina.fi).

Licensed under the [Apache License 2.0](LICENSE). Copyright 2026 Kipinä Software.
