#!/bin/sh
# isolagent drops your host's ~/.claude/CLAUDE.md into ~/.host-claude/
# (read-only) at start. opencode reads AGENTS.md, so copy it there; the
# host's version wins over edits made in an earlier sandbox.
if [ -f "$HOME/.host-claude/CLAUDE.md" ]; then
    cp "$HOME/.host-claude/CLAUDE.md" "$HOME/.config/opencode/AGENTS.md"
fi

# Host folders shared read-only (read_only in isolagent.toml) are listed in
# $ISOLAGENT_READ_ONLY. Tell the agent, in a section at the end of AGENTS.md
# that is rewritten at every start.
f="$HOME/.config/opencode/AGENTS.md"
[ -f "$f" ] && sed -i '/^<!-- isolagent: read_only -->$/,$d' "$f"
if [ -n "$ISOLAGENT_READ_ONLY" ]; then
    [ -s "$f" ] && [ -n "$(tail -c1 "$f")" ] && echo >> "$f" # the marker must start a line
    {
        printf '<!-- isolagent: read_only -->\n\n## Read-only folders\n\n'
        printf 'Besides /work, these host folders are readable here, at the same path as on the host. They are read-only: suggest changes to them instead of making them.\n\n'
        echo "$ISOLAGENT_READ_ONLY" | tr ':' '\n' | sed 's/^/- /'
    } >> "$f"
fi

# Plugins from the state folder, which isolagent shares from the host as
# ~/.local/share/opencode (on a Mac: ~/Library/Application Support/isolagent/
# state/<flavor>/). A checkout under plugins/<name>/, with package.json at its
# root, is listed in opencode's global config, and its npm dependencies are
# installed next to it on first use. So a private plugin needs no access from
# the image build, and a git pull on the host updates it. The folder is the
# agent's own state, so the agent user can edit what's in it.
state="$HOME/.local/share/opencode"
plugins=""
for dir in "$state"/plugins/*/; do
    dir="${dir%/}"
    [ -f "$dir/package.json" ] || continue
    if [ ! -d "$dir/node_modules" ]; then
        echo "installing the dependencies of plugin $(basename "$dir")" >&2
        if [ -f "$dir/package-lock.json" ]; then install="npm ci"; else install="npm install"; fi
        (cd "$dir" && $install --omit=dev --no-audit --no-fund >/dev/null) \
            || echo "failed; opencode starts without them" >&2
    fi
    plugins="$plugins $dir"
done
if [ -n "$plugins" ]; then
    # Add them to the plugins array, keeping whatever else the config has.
    node - $plugins <<'EOF' || echo "could not register the plugins" >&2
const fs = require("fs")
const file = `${process.env.HOME}/.config/opencode/opencode.json`
let config = {}
if (fs.existsSync(file)) config = JSON.parse(fs.readFileSync(file, "utf8"))
config.plugins = [...new Set([...(config.plugins ?? []), ...process.argv.slice(2)])]
fs.writeFileSync(file, JSON.stringify(config, null, 2) + "\n")
EOF
fi

# A plugin that keeps state outside opencode's state folder (XDG dirs under
# ~/.config, ~/.local/state, ~/.cache) loses it at the next start, since the
# disk is fresh; symlink such a dir into "$state" here if it should survive.

exec "$@"
