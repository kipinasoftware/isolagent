# Example kits

A kit is one tool or concern, built into a flavor's image after the flavor's own Dockerfile. A flavor
lists its kits in its `isolagent.toml` (`kits = ["node", "gh"]`), and an agent-neutral flavor picks
an agent kit with `agent = "claude"`. `isolagent init` copies each kit here into `flavors_dir/kits/`,
one by one, without overwriting your own. The README's "Kits" section has the rules.

| Kit | What it adds |
|---|---|
| `node` | Node.js and npm (Debian's), and the npm registry |
| `gh` | The GitHub CLI, with `$GH_TOKEN` (injected by the egress gate) |
| `claude` | Claude Code, as an agent kit: login kept per flavor, your `~/.claude` files merged in at start |
| `codex` | OpenAI's Codex CLI, as an agent kit (needs `node` before it): state kept per sandbox |
