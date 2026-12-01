# Runs at every start, before the agent. isolagent drops your host's ~/.claude/CLAUDE.md and
# settings into ~/.host-claude/ (read-only); copy them where Claude Code reads them.
for f in CLAUDE.md settings.json settings.local.json; do
    if [ -f "$HOME/.host-claude/$f" ]; then
        cp "$HOME/.host-claude/$f" "$CLAUDE_CONFIG_DIR/$f"
    fi
done

# Host folders shared read-only (read_only) are listed in $ISOLAGENT_READ_ONLY: tell the agent, in a
# section at the end of CLAUDE.md that is rewritten at every start.
f="$CLAUDE_CONFIG_DIR/CLAUDE.md"
[ -f "$f" ] && sed -i '/^<!-- isolagent: read_only -->$/,$d' "$f"
if [ -n "$ISOLAGENT_READ_ONLY" ]; then
    [ -s "$f" ] && [ -n "$(tail -c1 "$f")" ] && echo >> "$f"
    {
        printf '<!-- isolagent: read_only -->\n\n## Read-only folders\n\n'
        printf 'Besides /work, these host folders are readable here, at the same path as on the host. They are read-only: suggest changes to them instead of making them.\n\n'
        echo "$ISOLAGENT_READ_ONLY" | tr ':' '\n' | sed 's/^/- /'
    } >> "$f"
fi
