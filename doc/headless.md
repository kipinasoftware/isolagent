# Headless use: driving isolagent from a program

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
