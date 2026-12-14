<h1>
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="doc/assets/logo-dark.svg">
    <img src="doc/assets/logo-light.svg" alt="" width="96" height="96" align="absmiddle">
  </picture>
  isolagent
</h1>

**Run coding agents in their own microVM, with no network card and no access to your tokens.**

isolagent runs Claude Code, Pi, opencode, the Cursor CLI (Grok Build) or the Antigravity CLI (`agy`) on macOS (Apple Silicon, or Intel built from source) or Linux (x86_64,
also WSL2), each in a lightweight Linux VM with its own kernel. The agent sees your project folder
and nothing else of your machine. Its only way out is an egress gate on the host that allows the
domains you list and logs every request.

## Why

A coding agent runs commands you don't read first. Given your shell, it can read `~/.ssh`, use
your cloud logins, and send anything anywhere. Containers share your kernel, and most "sandbox"
modes still leave the network open. isolagent draws the line at a VM:

- **A kernel per agent.** Apple Virtualization.framework on a Mac, KVM with Cloud Hypervisor on
  Linux. A VM is ready in about 120 ms.
- **Deny by default.** No NIC; HTTP(S) only through the gate, by domain; every decision logged.
- **Credentials stay on the host.** The sandbox gets a placeholder `GH_TOKEN`; the gate adds the
  real token on the way to GitHub only. The same for Linear, Bedrock and your own tokens.
- **No root.** The agent runs as a normal user without `sudo`, so it can't change its managed
  policy or the trust store. Docker inside is rootless.
- **Fresh every start.** The system disk is a throwaway clone; only the project and the agent's
  login and history persist.

## How it works in practice

You describe the agent's image as a Dockerfile (a **flavor**; `isolagent init` gives you examples),
build it once, and then work as usual:

```sh
cd ~/git/my-project
isolagent run                  # the agent in a fresh microVM, the project as /work
```

In a second terminal, in the same folder:

```sh
isolagent exec                 # a shell in the same sandbox
isolagent egress-log           # what it reaches, live
isolagent allow pypi.org       # let this sandbox reach a host until it stops
isolagent down                 # stop it (or just quit the agent)
```

When something can't connect, `isolagent egress-log --summary` shows the denied domain; add it
to the flavor's `allow` list and it applies on the next request, with no restart. A repository can
bring its own settings (`.isolagent.toml`) or even its own flavor, which run only after you
approve that exact content.

Under the hood, a supervisor on the host owns the VM, the egress gate and a credential endpoint.
Inside, a small PID 1 (`agentd`) runs your sessions over vsock. Images are built from your
Dockerfile without Docker, in a builder VM. Details: [How it works](doc/how-it-works.md).

## Quick start

```sh
brew install kipinasoftware/tap/isolagent      # macOS; Debian/Ubuntu: apt, Fedora: dnf, see Getting started
isolagent init                                 # config + example flavors in ~/isolagent-flavors
isolagent build claude-sandbox                 # 1–2 minutes
cd ~/git/my-project && isolagent run           # /login the first time
```

[Getting started](doc/getting-started.md) has the requirements, Linux and WSL2 setup, and the
first login for each agent.

## Agent skills

Isolagent ships standard [Agent Skills](https://agentskills.io/specification) that work with coding
assistants that support `SKILL.md`. From your project, run `isolagent install-skills` to install all
three skills. The terminal prompt starts with both `.agents/skills/` and `.claude/skills/`
selected. Press Enter to install to both, or use the arrow keys and Space to change the selection.
With both selected, the skills are copied into `.agents/skills/` and `.claude/skills/` gets relative
symlinks to them. With only one selected, the skills are copied into that directory. If an existing
entry in `.agents/skills/` cannot be used as a skill, Claude Code gets its own copy.

```sh
isolagent install-skills
```

The project mount makes the installed skill folders available inside the VM, including
`isolagent-in-guest`. Use `--skill <name>` to install a specific skill.

`--yes` and non-interactive sessions install to both directories without prompting. `--list` shows
the bundled skills. Isolagent leaves existing entries alone. For other skills directories, copy a
folder from [`skills/`](skills/) by hand.

## Documentation

| | |
|---|---|
| [Getting started](doc/getting-started.md) | Requirements, install, first build and run; Ubuntu/AppArmor and Windows (WSL2) notes |
| [Commands](doc/commands.md) | Every command and `run` flag |
| [How it works](doc/how-it-works.md) | Architecture and the security model |
| [Egress](doc/egress.md) | Allow rules, the log, changing rules while running |
| [Credentials](doc/credentials.md) | GitHub, Linear, Anthropic, Vertex, AWS; keyrings and secret managers |
| [Model access](doc/models.md) | Per-project model choice, Amazon Bedrock |
| [Host ports and editors](doc/ports-and-editors.md) | Tunnels, publishing ports, Cursor / VS Code over SSH, the Cursor IDE over VNC, links in the host's browser |
| [Flavors, kits and images](doc/flavors.md) | Writing a flavor, a flavor in the project, kits, Docker inside |
| [Configuration](doc/configuration.md) | Which file holds what, every key, files on the host, `ISOLAGENT_CONFIG` |
| [Headless use](doc/headless.md) | Driving isolagent from a program: `up`, `exec --no-tty`, JSON output |
| [Limitations](doc/limitations.md) | Known gaps and what's been checked where |
| [Development](doc/development.md) | Source layout, tests, benchmarks |
| [FAQ](FAQ.md) | The "why does it do that" questions |
| [Contributing](CONTRIBUTING.md) | Building, testing and sending a change |
| [Code of conduct](CODE_OF_CONDUCT.md) | How we treat each other |
| [Security policy](SECURITY.md) | Reporting a vulnerability |

## Maintainer and license

isolagent is maintained by Kipinä Software. Core maintainer: Erkka Korpi (erkka.korpi@kipina.fi).

Licensed under the [Apache License 2.0](LICENSE). Copyright 2026 Kipinä Software.
