# Credentials

Read on the host when a sandbox starts:

| What | From | In the sandbox |
|---|---|---|
| Git author | `$GIT_USER_NAME`/`$GIT_USER_EMAIL`, else `git config` as git reads it in the project folder (the repo's own config and `includeIf` rules, then global) | `GIT_AUTHOR_*`, `GIT_COMMITTER_*` |
| GitHub | `$GH_TOKEN`, else `gh auth token` | A placeholder `GH_TOKEN`; the gate injects the real one for `.github.com` (also inside git's Basic auth) |
| Linear | `$LINEAR_API_KEY`, else the keychain item `linear-api-key` (Linux: Secret Service, see below) | A placeholder; injected for `mcp.linear.app`, `api.linear.app` |
| Cursor API key (optional) | `$CURSOR_API_KEY`, else the keychain item `cursor-api-key` (Linux: Secret Service) | A placeholder; injected for `api2.cursor.sh` only. Without it, the Cursor CLI uses `cursor-agent login`, kept in the state dir |
| Your own tokens (optional) | `[inject]` in the config names the env var and its hosts; read from `$<VAR>`, else the keychain item named after it in lower case with dashes (`MY_API_KEY`: `my-api-key`; Linux: Secret Service) | A placeholder; injected for those hosts only. For a tool in the image with its own API: an agent plugin, an MCP server, an internal model proxy |
| Claude subscription token (optional) | `$CLAUDE_CODE_OAUTH_TOKEN` (from `claude setup-token`), else the keychain item `claude-code-oauth-token` (Linux: Secret Service) | A placeholder; injected for `api.anthropic.com` only. With it set, the gate decrypts and re-encrypts `api.anthropic.com` traffic on the host to add the token, as it does for GitHub; without it, that traffic stays end to end. Without it, Claude Code uses its own `/login`, kept in the state dir. Set on the host, it applies to every sandbox and replaces that `/login` |
| Anthropic API key (optional) | `$ANTHROPIC_API_KEY`, else the keychain item `anthropic-api-key` (Linux: Secret Service) | `ANTHROPIC_API_KEY` (plain); without it, Claude Code uses its own `/login` |
| Bedrock API key | Only with `[bedrock]` and no `account`: `$AWS_BEARER_TOKEN_BEDROCK`, else the keychain item `bedrock-api-key` (Linux: Secret Service) | A placeholder `AWS_BEARER_TOKEN_BEDROCK`; injected for `bedrock.<region>.amazonaws.com` and `bedrock-runtime.<region>.amazonaws.com` only (see [Amazon Bedrock](models.md#amazon-bedrock)) |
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

**The Antigravity CLI's Google login lives in the VM.** agy has no API key the gate could inject:
its Google login (a refresh token) is kept in files in the state folder, as Cursor's session is.
With `[vertex]` it uses your host's gcloud login through the metadata emulation instead, so no
token is stored in the VM. A Gemini API key can't be injected either: the Gemini API takes it in
`x-goog-api-key` or `key=`, and the gate swaps placeholders only in `Authorization`. See
[The Antigravity CLI](flavors.md#the-antigravity-cli-agy).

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
