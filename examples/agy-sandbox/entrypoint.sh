#!/bin/sh
# ~/.config/antigravity points here (see the Dockerfile). The state folder is
# shared in at start, so the folder can't come with the image.
mkdir -p "$HOME/.gemini/antigravity-config"

# Linear's MCP server, when the host has a Linear key. agy sends MCP headers
# as written, without expanding ${LINEAR_API_KEY}, so this start's placeholder
# goes into its config; the egress gate swaps in the real key for Linear only.
if [ -n "$LINEAR_API_KEY" ]; then
    agy mcp add --header "Authorization: Bearer $LINEAR_API_KEY" linear https://mcp.linear.app/mcp >/dev/null
fi

exec "$@"
