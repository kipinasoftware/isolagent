---
name: isolagent-run
description: Run and troubleshoot Isolagent sandboxes from the host. Use when someone wants to set up Isolagent, start or join a sandbox, run a project's tests in it, or diagnose a startup, egress, or port problem from the host.
license: Apache-2.0
---

# Run Isolagent

Run the `isolagent` CLI on the machine that owns the VM. Use the user's project directory and keep
the same `ISOLAGENT_CONFIG` across commands if one is set. Start with `isolagent --version`,
`isolagent ps --json`, or `isolagent flavors --json` as needed to find the running sandbox or
available image. Match the sandbox's `workdir` to the project before using its name.

## Start or use a sandbox

- For a first install, use the platform's [getting-started guide](https://github.com/kipinasoftware/isolagent/blob/main/doc/getting-started.md).
  `isolagent init` writes starter config and example flavors without overwriting existing files.
  Build the chosen flavor with `isolagent build <flavor>` when its image is missing. For a
  project-owned flavor, follow the approval and `build --project` workflow below.
- Use `isolagent run` in a terminal when the user wants the agent's interactive UI. The first
  interactive session owns the VM's lifetime. If a VM for the project is already running, `run`
  joins it.
- For scripts or an assistant shell without a TTY, reuse the project's VM if it is running.
  Otherwise start it with `isolagent up --json`. The JSON gives the actual sandbox `name`,
  `guest_workdir`, and `already_running` status. Run the project's usual command with
  `isolagent exec --name <name> --no-tty -- <command> [args...]`. The default guest working
  directory is the project mount. If needed, use a guest path with `--cwd`. Clean up a VM you
  started for a one-off command once the work is done. Leave an existing VM available to its users.
- If `up` exits 3, show the project contents or diff that require approval. After the user approves
  that content, use `isolagent approve --hash <hash> <project-dir>`. If `up` exits 4, build the
  missing flavor or rebuild a stale project flavor with `isolagent build --project <project-dir>`.
  Use the same `--name` with `build --project` if the approval was recorded for a named sandbox.
  If `exec --no-tty` reports an older guest without separate stderr support, rebuild the image and
  restart the sandbox before retrying. [Headless use](https://github.com/kipinasoftware/isolagent/blob/main/doc/headless.md)

## Diagnose failures

- For startup or runtime failures use `isolagent logs <name>` for supervisor messages and
  `isolagent logs --console <name>` for guest boot messages and kernel errors. Before restarting,
  check whether the VM has other sessions with `isolagent ps --json`.
- For a failed network request, run `isolagent egress-log --summary <name>` and find the denied
  hostname that matches the failing operation. Check the denial reason before proposing a rule.
  An allowed connection can still fail upstream, and an explicit deny wins over an allow.
  If the user authorizes access for this run, use `isolagent allow <name> <hostname>` and retry
  the failing operation. Use an exact hostname where possible. If the user asks to keep the rule,
  `isolagent allow --save <name> <hostname>` writes it into `.isolagent.toml` for approval at the
  next start. [Egress rules and logs](https://github.com/kipinasoftware/isolagent/blob/main/doc/egress.md)
- For a guest dev server the host should reach, check that it is listening on guest loopback and
  use `isolagent ports <name> -p <host-port>:<guest-port>` to publish it on host loopback.
  For a guest client that needs an existing host service, inspect `tunnel_ports` instead.
  [Ports and editors](https://github.com/kipinasoftware/isolagent/blob/main/doc/ports-and-editors.md)
