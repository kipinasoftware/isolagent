# Contributing to isolagent

Thanks for helping. Bug reports, fixes, docs and new checks on platforms we haven't tried are all
welcome.

## Before you start

- **A security problem?** Don't open an issue: see [SECURITY.md](SECURITY.md).
- **A bug:** open an issue with `isolagent --version`, the host OS, what you ran, and what
  `isolagent logs --console` or `isolagent egress-log --summary` showed, if it's relevant.
- **A larger change** (a new command, a config key, anything that touches the security model):
  open an issue first, so we can agree on the shape before you write it. isolagent is a security
  boundary, so a feature that widens what the sandbox can reach needs a good reason.

## Building and testing

You need Go (the version in `src/go.mod`), `make`, and on macOS Xcode's command line tools. The
full setup is in [Getting started](doc/getting-started.md#2-install-isolagent) ("From source"),
and the source layout in [Development](doc/development.md).

```sh
make assets       # one-time downloads: guest kernel, Alpine rootfs
make all          # bin/isolagent (codesigned on the Mac), agentd, the builder initrd
make test         # unit tests, no VM needed: what CI runs on Linux and macOS
make sast         # gosec and govulncheck: also run in CI
make test-guest   # agentd's Linux-only tests, inside a real VM
```

On the Mac, always build with `make`, not `go build`: the binary must be codesigned with
`vz.entitlements`, or Virtualization.framework refuses to start a VM.

Code that needs a real VM is kept thin and checked end to end. If your change touches the VM, the
egress gate or credentials, run `isolagent build` and `isolagent run` on your platform and say in
the pull request what you checked, and where.

## Pull requests

- Branch from `main` and open the pull request against it. Keep one change per pull request.
- Tests for new logic. `make test` and `make sast` must pass; CI runs both.
- Format Go with `gofmt`.
- Update the docs in `doc/` (and `README.md` if it's in the summary) in the same pull request when
  behaviour, a flag or a config key changes.
- Commit messages start with the area and say what changed:
  `run: say a missing image before making the sandbox's instance dir`.

## License

isolagent is licensed under the [Apache License 2.0](LICENSE). Unless you say otherwise, what you
contribute is under the same license (section 5 of the license).

## Code of conduct

Everyone taking part is expected to follow the [code of conduct](CODE_OF_CONDUCT.md).
