#!/bin/sh
# isolagent drops your Mac's ~/.claude/CLAUDE.md and settings into
# ~/.host-claude/ (read-only) at start. Copy them where Claude Code reads
# them; the Mac's versions win over edits made in an earlier sandbox.
for f in CLAUDE.md settings.json settings.local.json; do
    if [ -f "$HOME/.host-claude/$f" ]; then
        cp "$HOME/.host-claude/$f" "$CLAUDE_CONFIG_DIR/$f"
    fi
done

# Host folders shared read-only (read_only in isolagent.toml) are listed in
# $ISOLAGENT_READ_ONLY. Tell the agent, in a section at the end of CLAUDE.md
# that is rewritten at every start.
f="$CLAUDE_CONFIG_DIR/CLAUDE.md"
[ -f "$f" ] && sed -i '/^<!-- isolagent: read_only -->$/,$d' "$f"
if [ -n "$ISOLAGENT_READ_ONLY" ]; then
    [ -s "$f" ] && [ -n "$(tail -c1 "$f")" ] && echo >> "$f" # the marker must start a line
    {
        printf '<!-- isolagent: read_only -->\n\n## Read-only folders\n\n'
        printf 'Besides /work, these host folders are readable here, at the same path as on the host. They are read-only: suggest changes to them instead of making them.\n\n'
        echo "$ISOLAGENT_READ_ONLY" | tr ':' '\n' | sed 's/^/- /'
    } >> "$f"
fi

exec "$@"
