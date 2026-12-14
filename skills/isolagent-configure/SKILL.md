---
name: isolagent-configure
description: Configure Isolagent for a project or team. Use when someone wants reproducible sandbox tooling, a project-owned flavor, persistent egress rules, setup commands, read-only shares, or model and credential configuration.
license: Apache-2.0
---

# Configure Isolagent

Read the current `.isolagent.toml`, the selected flavor, and any relevant project setup files before
editing. Use the project's actual toolchain, package endpoints, and setup commands. Consult the
[configuration reference](https://github.com/kipinasoftware/isolagent/blob/main/doc/configuration.md)
for the exact keys and their scope.

| File | What belongs there |
| --- | --- |
| Host `config.toml` | Accounts and credential sources, host-specific paths, provider defaults, and default VM size. Respect `ISOLAGENT_CONFIG` if set. |
| Flavor `isolagent.toml` | Egress and setup required by the image and its tools. Host-owned flavors can also set VM size and use kits. |
| Project `.isolagent.toml` | The repository's extra egress, setup, read-only shares, and optional project-owned flavor. Keep it portable across teammates' checkouts. |

## Choose the smallest change that fits

- Add repository-specific requirements to `.isolagent.toml` if the existing image is sufficient.
  Use exact outbound hostnames when possible. Treat `.example.com` as access to the domain and
  all subdomains. A `!` deny takes precedence. Give the user the reason for each new host or
  share. The documented `tunnel_ports` direction is guest to host.
- Put OS-level tools or other dependencies needed on every start into a flavor's Dockerfile.
  For a versioned team setup, set `flavor = ".isolagent/claude-dev"` in `.isolagent.toml` and
  put the Dockerfile and `isolagent.toml` in that directory. Use the appropriate example flavor
  for the agent. The directory's name selects the agent. Preserve the non-root image user,
  `/work` working directory, and any entrypoint and state paths the agent needs. Keep `kits`,
  `cpus`, and `memory_mib` out of a project-owned flavor. Keep host config and host-owned flavors
  outside writable guest shares. [Flavors and examples](https://github.com/kipinasoftware/isolagent/blob/main/doc/flavors.md)
- Keep credentials and their sources on the host according to the provider's setup. Where the
  service supports injection, configure the destination in the host's `[inject]` and allow only
  the required endpoints in egress policy. Preserve the distinction between injected placeholders,
  agent logins, and provider credentials delivered to the guest. Keep raw tokens out of project
  files and logs. [Credentials](https://github.com/kipinasoftware/isolagent/blob/main/doc/credentials.md)
  · [Model access](https://github.com/kipinasoftware/isolagent/blob/main/doc/models.md)

## Review and apply

Show the user what changes in destinations, shares, setup commands, or image content. On the host,
`isolagent approve --json <project-dir>` reports the current content for review. Once the user
authorizes it, `isolagent approve --hash <hash> <project-dir>` approves that exact content. If the
hash changes, review the new content before approving it. `isolagent build --project <project-dir>`
builds an approved project flavor. Build a host-owned flavor with `isolagent build <flavor>`.

A host-owned flavor's `allow` is live-reloaded. Project settings and project-owned flavors take
effect on the next start from approved content. A change to the Dockerfile or other image inputs
needs a rebuild. If validating a config change in a running project, schedule any required restart
around existing sessions and verify the intended setup or command inside the resulting sandbox.
