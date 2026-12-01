# Kits: implementation proposal

Covers #8 (kits for flavors) and #31 (composable flavors, agent kits, build manifest). #31 keeps #8
as its first phase, so this is one plan in three phases, each a separate PR that ships on its own.

## Decisions on the open questions

| Question | Proposal | Why |
|---|---|---|
| Where the build records kits (#31) | A sidecar `<image>.kits.json` next to the `.ext4`, written by the build. `image.json` gets the same `kits: [{name, sha256}]` for provenance. | The host can't read `image.json` without mounting the ext4. A sidecar already exists for project flavors (`<image>.flavor`, `cmd/isolagent/projectflavor.go`), so this is the same pattern, and it works for `images/<flavor>-<hash>.ext4` too. |
| Kit `!host` vs flavor allow (#8, #31) | Kit rules join the flavor's rules in one `egress.Policy`: a deny anywhere wins. | That is what `Policy` already does for a single file; no new semantics. A flavor that wants a host back drops the kit. |
| Kits in a project's flavor (`.isolagent/claude-dev`) | Refused in phase 1. | The kit files live in `flavors_dir`, outside the approved snapshot, so the snapshot digest wouldn't cover them. Revisit if asked. |
| Shared `bases/` vs one Dockerfile per flavor (#31) | One Dockerfile per flavor in phase 2; shared bases with phase 3 caching. | Bases only pay off once the base image is cached. |
| Agent kit named like a built-in agent (#31) | Allowed: `agent = "claude"` in a `claude-*` flavor replaces the built-in command. | Same rule everywhere, no special case. |
| `isolagent kit add` on a running sandbox (#8) | Not planned. | Runs as root in a VM the agent may have changed; a rebuild is the honest path. |

## Phase 1: tool kits (#8 + manifest, kit `env`)

### Layout

```
<flavors_dir>/
  kits/<name>/Dockerfile       # fragment: RUN, COPY, ENV, ARG, WORKDIR, USER
  kits/<name>/isolagent.toml   # allow, tunnel_ports, setup, env
  claude-sandbox/isolagent.toml  # kits = ["node", "gh"]
```

`flavor.Names` already skips `kits/` (its name doesn't start with an agent), so it never shows up as
a flavor.

### Config: `internal/config/settings.go`

- `Settings.Kits []string` (`toml:"kits"`), `Settings.Env []string` (`toml:"env"`, `NAME=value` pairs,
  checked with the existing `envName`).
- New `CheckKits(s *Settings, flavorsDir string) error`: names match the flavor name regexp (move
  `validName` from `internal/flavor` to `config`, or export it), no duplicates, `kits/<name>/`
  exists. Called where a flavor's settings are loaded for build and run.
- `kits` in a project's `.isolagent.toml`: error in `ParseSettings` callers for the project file
  (`cmd/isolagent/main.go`, `projectflavor.go`), like the existing `flavor` check in
  `projectflavor.go:96`. Same for a project flavor's own `isolagent.toml` (decision above).
- A kit's own `isolagent.toml` may not set `kits`, `flavor`, `model_access` or `read_only`:
  `LoadKit(dir) (*Settings, error)` wraps `LoadSettings` and rejects them.

### Build: `internal/image`

- `ParseFragment(r io.Reader)`: `Parse` without the FROM rule; rejects `FROM`, `ENTRYPOINT`, `CMD`.
  Smallest change: give `Parse` an internal `fragment bool` and keep the existing loop.
- `Options.Kits []Kit` where `Kit{Name, Dir string}`. `Build` already takes `os.Root` for the build
  dir (`builder.context`); for each kit:
  1. save `user`, `workdir`, `context`;
  2. set `user = "root"`, `context = os.OpenRoot(kit.Dir)`;
  3. apply the fragment's instructions with the existing `b.apply`; step lines read
     `==> Step n/m: [node] RUN …`;
  4. restore `user`, `workdir`, `context`. `env` is kept; kit `ARG`s are dropped (reset `b.args`).
- Kit steps run before the "Finishing the image" uid alignment, so files a kit creates as the
  flavor's user get renumbered too.
- Hash each kit (`Dockerfile` + `isolagent.toml` + every file COPY could read, i.e. the dir walked
  like `flavor.Snapshot` does) into `sha256`. Record in `proto.ImageConfig.Kits` and write
  `<output>.kits.json` with `{name, sha256, allow, tunnel_ports, setup, env}` per kit, as built.
- `cmd/isolagent/build.go` `buildFlavor`: load the flavor's settings, resolve kits, pass them in,
  write the sidecar after a successful build only (a failed build leaves the old one with the old
  image).

### Run: `cmd/isolagent`

- Read `<image>.kits.json` at start (missing = no kits; images built before this feature keep
  working). New small file `kits.go`: `loadManifest(image) ([]KitManifest, error)` and
  `staleKits(manifest, flavorSettings, flavorsDir) []string` (listed vs built names, and hashes of
  the kit dirs now). Stale = one `log.Printf` warning to rebuild, not an error.
- Egress (`egress.go` `startGateway`): the `load` passed to `egress.NewLivePolicy` becomes
  `config.AllowRules` plus the manifest's kit rules appended. The flavor file stays live-reloaded;
  kit rules are fixed for the sandbox's life.
  - Edge case: `LivePolicy.reload` treats a missing flavor file as deny-all and never calls `load`.
    Kit rules must survive that, so pass them as a separate `base []string` field on `LivePolicy`
    merged in `reload` (one field, both paths), rather than inside `load`.
- Tunnel ports (`prepare`, `main.go:443`): append the manifest's `tunnel_ports`.
- Setup (`setupCommands`, `main.go:552`): kits' setup first, in list order, then flavor, then project.
- Env: kits' `env`, then the flavor's (`Flavor.Env`), so the flavor wins on a clash.

### Not in phase 1

Kit `state` (needs the per-kit share layout; it lands with agent kits, which need it most),
`start.sh`, `[agent]`, example kits in `isolagent init`, bundles.

### Tests

- `image`: fragment parse rejects FROM/ENTRYPOINT/CMD; after a kit that sets `USER x` and
  `WORKDIR /y`, the next flavor step runs as the flavor's user in its workdir; COPY in a kit reads
  the kit dir and can't escape it; ENV from a kit is in `image.json`. The existing fake `Guest`
  in `build_test.go` covers this without a VM.
- `config`: `kits` rejected in a project file and in a kit file; bad names, duplicates, missing
  dir.
- `egress`: kit rules allow with a missing flavor file; a kit deny beats a flavor allow.
- `cmd/isolagent`: rules come from the manifest, not the kit's file on disk; stale warning when
  the list or a hash differs.

### Docs

README "Writing a flavor" → "Kits": layout, allowed instructions, run as root, what's restored,
rebuild after a change, kits are per flavor (not per project), and the shared-VM trade-off.

## Phase 2: agent kits and agent-neutral flavors (#31)

Implemented, with the rest of phase 1 (kit `state`, example kits in `isolagent init`). Differences
from this sketch: `KIT_USER`/`KIT_HOME` are build args set for each kit (not only when kits start),
and `KIT_HOME` is `/home/<user>`; the build creates each kit's state folder as the user; and a
kit's state may not overlap the flavor's (a `claude` kit in a `claude-*` flavor).

- Kit `isolagent.toml`: `state`, `state_per_sandbox`, `[agent] command/continue/resume`. `[agent]`
  rejected outside kits.
- Flavor `agent = "<kit>"`: must name a listed agent kit. `flavor.Flavor.Agent/Continue/Resume`
  come from the manifest's `[agent]` instead of the built-in table.
- Agent-neutral flavors: `flavor.CheckName` accepts names without an agent prefix when the flavor
  sets `agent` (or none: `run` starts zsh). User `agent`, home `/home/agent`. The builder adds an
  entrypoint that runs the kits' `start.sh` and `exec "$@"`.
- Built-in-agent flavors with `start.sh` kits: the builder wraps the existing `ENTRYPOINT` with a
  runner, so flavor entrypoints don't change.
- `KIT_USER` / `KIT_HOME` as build ARGs set when kits start.
- State shares per kit: `<state>/<flavor>/<kit>/`, or `…/instances/<name>/<kit>/` with
  `state_per_sandbox`, through `instance.NewPlan`. This generalizes `flavor.DB` (opencode's
  per-sandbox SQLite); opencode keeps its current path until it becomes a kit.
- Kits named `claude` / `opencode` get the model env and host files from `internal/flavor`'s
  existing functions.
- Example kits (`node`, `gh`, `claude`, `codex`) in `isolagent init`, copied one by one without
  overwriting.

## Phase 3: later

Base-image caching (kit change rebuilds only kit steps), bundles (`kits` inside a kit), shared
`bases/`.

## Risks

- **Kits run as root** in the build. They're the user's own files in `flavors_dir`, same trust as
  the flavor Dockerfile, so no new boundary; refusing kits in project flavors keeps it that way.
- **One VM, one user**: a kit's hosts open for every program in the sandbox, and agent kits can
  read each other's logins. Documented, not enforced.
- **Old images**: no sidecar means no kits, so nothing changes for existing images.
