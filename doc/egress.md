# Egress: rules, log and runtime changes

**Rules** are the `allow` list in the flavor's `isolagent.toml`
([Settings](configuration.md#settings-a-flavors-isolagenttoml-a-projects-isolagenttoml)):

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
