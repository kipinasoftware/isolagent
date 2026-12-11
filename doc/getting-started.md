# Getting started

isolagent ships no agent images: you describe them yourself, as a Dockerfile per agent (a
**flavor**). So a first setup has four parts: install isolagent, let `isolagent init` write the
config and the example flavors, adjust them, build the image. After that, using it is `cd` into a
project and `isolagent run`.

### 1. Check the requirements

**macOS**

- A Mac with **Apple Silicon** and a recent macOS. Nothing else: Virtualization.framework is part
  of macOS.
- An **Intel Mac** works too, [built from source](#2-install-isolagent) only: there's no Intel release or
  Homebrew cask. `make` picks the x86_64 guest kernel and Alpine files by itself.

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
- For [read-only folders](configuration.md#settings-a-flavors-isolagenttoml-a-projects-isolagenttoml) (`read_only`,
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
  see [Credentials](credentials.md#credentials).

**Windows:** Windows 11 with WSL2 runs the Linux build, in a Linux distribution of WSL's; see
[Windows (WSL2)](#windows-wsl2).

**Both, optional:** `gh auth login` (GitHub inside the sandbox, without your token entering it) and
`git config --global user.name` / `user.email` (the commit author inside; a repo's own `user.email`, or one from an `includeIf`,
wins for that project). isolagent reads the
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

#### Windows (WSL2)

Windows has no backend of its own, but WSL2 is a Linux VM, and on Windows 11 it has nested
virtualization: `/dev/kvm` exists inside it, so the Linux build runs there unchanged, its microVMs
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
  connected with the host entry from [Editors over SSH](ports-and-editors.md#editors-over-ssh-cursor-vs-code-copilot),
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

**Debian and Ubuntu, with apt.** The signed apt repository at `apt.isolagent.dev` (x86_64; Debian 12
and 13, Ubuntu 22.04 and 24.04 are tested on every release). The package recommends virtiofsd,
which apt installs where the distribution has it; `install-deps.sh` then adds Cloud Hypervisor,
which no distribution packages yet, and a newer virtiofsd where yours is missing or older than
1.11. The `/dev/kvm` note below applies here too.

```sh
sudo install -d /etc/apt/keyrings
sudo curl -fsSL https://apt.isolagent.dev/isolagent-archive-keyring.gpg -o /etc/apt/keyrings/isolagent.gpg
sudo tee /etc/apt/sources.list.d/isolagent.sources >/dev/null <<'SRC'
Types: deb
URIs: https://apt.isolagent.dev
Suites: stable
Components: main
Signed-By: /etc/apt/keyrings/isolagent.gpg
SRC
sudo apt update && sudo apt install isolagent
/usr/lib/isolagent/scripts/install-deps.sh
```

Later releases come with `sudo apt upgrade`. The key's fingerprint is in
[SECURITY.md](../SECURITY.md#apt-repository-signing-key).

**Fedora, with dnf.** The signed dnf repository at `apt.isolagent.dev/rpm` (x86_64; Fedora 43 and
44 are tested on every release), signed with the same key as apt. dnf also installs virtiofsd,
which Fedora packages new enough; `install-deps.sh` then adds Cloud Hypervisor. The `/dev/kvm` note
below applies here too.

```sh
sudo curl -fsSL https://apt.isolagent.dev/rpm/isolagent.repo -o /etc/yum.repos.d/isolagent.repo
sudo dnf install isolagent      # confirm the key's fingerprint when asked
/usr/lib/isolagent/scripts/install-deps.sh
```

Later releases come with `sudo dnf upgrade`.

**Linux, from a release.** Each release has an x86_64 tarball with the binary, the guest kernel
and the builder initrd, so there's nothing to build. Cloud Hypervisor and virtiofsd from step 1 are
still needed: `scripts/install-deps.sh` in the tarball installs both (Cloud Hypervisor's static
binary into `~/.local/bin`, and virtiofsd with your package manager, or its static release when
the package is older than 1.11). isolagent finds that Cloud
Hypervisor even when `~/.local/bin` isn't on `PATH` yet. If the script warns about `/dev/kvm`, run
`sudo usermod -aG kvm $USER` and **log out and in again**: group changes reach only new logins, and
until then `isolagent build` and `up` fail with a "needs access to /dev/kvm" hint.

```sh
v=$(curl -fsSLo /dev/null -w '%{url_effective}' https://github.com/kipinasoftware/isolagent/releases/latest)
v=${v##*/}   # the latest release's tag, e.g. v1.11.0; or set it to pin a version
mkdir -p ~/.local/share/isolagent ~/.local/bin
curl -fsSL https://github.com/kipinasoftware/isolagent/releases/download/$v/isolagent-$v-linux-amd64.tar.gz \
  | tar -xz -C ~/.local/share/isolagent
ln -sfn ~/.local/share/isolagent/isolagent-$v-linux-amd64/bin/isolagent ~/.local/bin/isolagent
~/.local/share/isolagent/isolagent-$v-linux-amd64/scripts/install-deps.sh
```

The binary finds the kernel and initrd next to itself, through the link, so keep the directory. To
upgrade, run the same lines again: the link moves to the new version, and the old directory can
be deleted.

**From source.** Needs Go 1.26, `make`, `curl`, GNU `tar` and `zstd` (on Fedora:
`sudo dnf install golang make curl tar zstd`), and on macOS Xcode's command line tools
(`xcode-select --install`), for cgo and `codesign`.

```sh
git clone https://github.com/kipinasoftware/isolagent.git ~/git/isolagent
cd ~/git/isolagent
make assets      # one-time downloads: the guest kernel (arm64 on Apple Silicon, x86_64 on Intel Macs and Linux), Alpine minirootfs + a few pinned apks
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
the required `flavors_dir`, and copies the example flavors into `~/isolagent-flavors/`: starter images for
Claude Code, opencode, Cursor CLI (Grok Build), Antigravity CLI (`agy`) and Pi. It never overwrites
what exists, so it's safe to run again. `isolagent init --project` writes a commented
`.isolagent.toml` into a project.

```
~/isolagent-flavors/
  claude-sandbox/                 # the flavor's name: "claude" picks the agent
    Dockerfile                    # what's installed in the sandbox
    entrypoint.sh                 # copies your own CLAUDE.md and settings in, then runs the agent
    isolagent.toml                # the flavor's settings: what the sandbox may reach (Anthropic and GitHub)
  agy-sandbox/
  cursor-sandbox/
  opencode-sandbox/
  pi-sandbox/
```

Each flavor directory holds a `Dockerfile`, an optional `entrypoint.sh` and an `isolagent.toml` (what the
sandbox may reach). Keep it outside this repository, since it's yours to change. Add the tools
your projects need to the `Dockerfile`, and the domains they reach to the `allow` list in
`isolagent.toml`. For a second flavor of the same agent (another repository with different tools),
copy it under another name, e.g. `claude-second-sandbox` ([how names work](flavors.md#flavors-and-images)).
[Writing a flavor](flavors.md#writing-a-flavor) has what isolagent expects from each agent.

In the commands below, `<flavor>` is the one you use: `claude-sandbox`, `opencode-sandbox`,
`cursor-sandbox`, `agy-sandbox` or `pi-sandbox`, or a name you copied. So `isolagent build <flavor>` is e.g. `isolagent build cursor-sandbox`.

### 4. Adjust the config

Open `~/.config/isolagent/config.toml` and uncomment what your flavor needs. VM size and `[aws]`
are shared. `[vertex]` is for Claude Code, opencode and agy, `[bedrock]` for Claude Code and opencode
only; skip both for the Cursor CLI or Pi. First login for each flavor is in the [table after you run it](#which-flavor-login-and-extras).
Every key is explained in the file and in [Configuration](configuration.md#configuration-which-file-holds-what).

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
| `cursor-sandbox` (Cursor IDE, VS Code, Copilot) | the editor's login on the **host** | Same image. Extra steps: [Editors over SSH](ports-and-editors.md#editors-over-ssh-cursor-vs-code-copilot) (`authorized_keys`, uncomment download hosts, `isolagent run -p 2222`). Terminal, file edits and tools run in the VM; model traffic stays on the host. Copilot in VS Code is not yet checked end to end |
| `pi-sandbox` | Use `/login` for the provider's API key, or configure a host OpenAI key with `[inject]` | Choose the model with `/model`. See [Pi coding agent](flavors.md#pi-coding-agent) for provider hosts, persistent state and headless use |
| `agy-sandbox` | agy's Google account login: copy the link it prints into the host's browser, then paste the code back. Or `[vertex]` in `config.toml` for ADC | Login, settings and conversations live in `~/.gemini` (the state folder). Run one agy sandbox at a time: see [The Antigravity CLI](flavors.md#the-antigravity-cli-agy) |
| `cursor-desktop` (Cursor IDE in the VM) | the IDE's login, opened in the host's browser | `-p 5901`, then `open vnc://127.0.0.1:5901`: [The Cursor IDE in the sandbox](ports-and-editors.md#the-cursor-ide-in-the-sandbox). All its traffic, model requests included, passes the gate |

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
`isolagent.toml` lets every sandbox reach it, with no restart (see [Egress](egress.md#egress-rules-log-and-runtime-changes)).
