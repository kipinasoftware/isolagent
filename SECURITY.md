# Security policy

isolagent is a security boundary: it exists to keep a coding agent away from your host, your
network and your credentials. We treat a way around that boundary as a serious bug.

## Reporting a vulnerability

**Don't open a public issue.** Report it privately, either way:

- GitHub: [Report a vulnerability](https://github.com/kipinasoftware/isolagent/security/advisories/new)
  (the repository's Security tab, private vulnerability reporting).
- Email: <security@kipina.fi>

Please include the isolagent version (`isolagent --version` or the release tag), the host OS, the steps
to reproduce, and what an agent inside the sandbox could do as a result.

## What to expect

- An acknowledgement within 3 business days, and our assessment within 10.
- A fix in a new release, with a GitHub security advisory that credits you unless you'd rather not
  be named.
- Coordinated disclosure: please give us 90 days, or until the fix is released if that's sooner,
  before you publish. Tell us if you need a different timeline.

## Supported versions

Only the latest release gets security fixes. Upgrade before reporting if you can.

## apt repository signing key

`apt.isolagent.dev` and its dnf repository at `apt.isolagent.dev/rpm` are signed with this key,
also in the repository as [`packaging/deb/isolagent-archive-keyring.gpg`](packaging/deb/isolagent-archive-keyring.gpg)
and, armored for rpm, [`packaging/rpm/RPM-GPG-KEY-isolagent`](packaging/rpm/RPM-GPG-KEY-isolagent):

```
isolagent apt repository <security@kipina.fi>
Primary key:  465F CE6F 2665 5F7A 2FD5  1E75 AFC4 8CB4 CF52 A2A0  (RSA 4096, certify only, kept offline)
Signing key:  6B5F F84A 2F9E 7163 688C  C419 4B12 4D51 F784 7553  (RSA 4096, expires 2028-12-02)
```

Check a downloaded keyring with `gpg --show-keys /etc/apt/keyrings/isolagent.gpg`. The signing
subkey is renewed under the same primary key before it expires, so the keyring only needs
refreshing then, never replacing.

## Scope

In scope: anything that breaks the [security model](doc/how-it-works.md#security-model) from inside the
sandbox. For example:

- Reading or writing host files outside the shared folders, or writing to a `read_only` share.
- Reaching the network, a host port or a domain that the egress rules don't allow.
- Getting a real credential (`GH_TOKEN`, a Bedrock API key, an `[inject]` variable, cloud
  credentials) instead of its placeholder, or misusing the per-install CA beyond its credential hosts.
- Getting root in the guest, opening a root session, or changing `/etc/claude-code` or the trust
  store.
- Getting the host to use an `.isolagent.toml` or project flavor that you didn't approve.
- Running code on the host through isolagent, its supervisor, the egress gate or the image builder.

Out of scope:

- Anything the agent may legitimately do with the project folder and the allowed domains, such as
  pushing to an allowed GitHub repository with your token.
- The items under [Limitations and known gaps](doc/limitations.md), such as Cloud
  Hypervisor not being jailed beyond its own seccomp filters, or the model traffic of editors over SSH.
- Bugs in Apple's Virtualization.framework, KVM, Cloud Hypervisor or `virtiofsd` themselves: report
  those upstream. Tell us too if isolagent should defend against them.
