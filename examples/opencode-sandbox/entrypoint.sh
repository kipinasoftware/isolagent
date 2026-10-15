#!/bin/sh
# isolagent drops your host's ~/.claude/CLAUDE.md into ~/.host-claude/
# (read-only) at start. opencode reads AGENTS.md, so copy it there; the
# host's version wins over edits made in an earlier sandbox.
if [ -f "$HOME/.host-claude/CLAUDE.md" ]; then
    cp "$HOME/.host-claude/CLAUDE.md" "$HOME/.config/opencode/AGENTS.md"
fi

exec "$@"
