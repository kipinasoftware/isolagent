#!/bin/sh
# ~/.config/cursor points here (see the Dockerfile). The state folder is
# shared in at start, so the folder can't come with the image.
mkdir -p "$HOME/.cursor/config"

# Editors over SSH. Their server goes to the state folder too, so it isn't
# downloaded at every start. An SSH session doesn't get the agent's env (the
# proxy, the CA, the placeholders), so sshd hands it this one.
if grep -q '^[^#]' "$HOME/.ssh/authorized_keys"; then
    mkdir -p "$HOME/.cursor/cursor-server" "$HOME/.cursor/vscode-server"
    ln -sfn "$HOME/.cursor/cursor-server" "$HOME/.cursor-server"
    ln -sfn "$HOME/.cursor/vscode-server" "$HOME/.vscode-server"
    env | grep -E '^[A-Za-z_][A-Za-z0-9_]*=' > "$HOME/.ssh/environment"
    /usr/sbin/sshd -f "$HOME/.ssh/sshd_config"
fi

exec "$@"
