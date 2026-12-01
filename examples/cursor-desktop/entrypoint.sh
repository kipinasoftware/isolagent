#!/bin/sh
mkdir -p "$HOME/.cursor/desktop-config" "$HOME/.cursor/config" "$HOME/.vnc"

# A fresh VNC password each start: the port is on the Mac's 127.0.0.1, but any local
# process could reach it. VNC passwords are 8 characters at most.
pw=$(head -c 64 /dev/urandom | tr -dc 'a-zA-Z0-9' | head -c 8)
echo "$pw" | vncpasswd -f > "$HOME/.vnc/passwd" && chmod 600 "$HOME/.vnc/passwd"
# Also in plain text, for when the line below has scrolled away or been drawn over:
# isolagent exec <name> -- cat /home/cursor/.vnc/password
(umask 077; echo "$pw" > "$HOME/.vnc/password")

# Display :1 is port 5901, on the guest's 127.0.0.1 only; run -p 5901 publishes it. It's twice
# the size Cursor draws at (--force-device-scale-factor=2), so it stays sharp on a Retina display.
Xvnc :1 -localhost -rfbauth "$HOME/.vnc/passwd" -geometry 2560x1600 -depth 24 \
    > "$HOME/.vnc/xvnc.log" 2>&1 &
for _ in 1 2 3 4 5 6 7 8 9 10; do [ -e /tmp/.X11-unix/X1 ] && break; sleep 0.5; done
openbox > "$HOME/.vnc/openbox.log" 2>&1 &

# xdg-open prints links here, to this session's terminal.
tty > "$HOME/.vnc/tty" 2>/dev/null
# Cursor's lock and IPC socket go to a local folder, not ~/.config/Cursor: that's the state folder,
# shared from the Mac, where a socket file from an earlier start lingers and stops Cursor starting.
export XDG_RUNTIME_DIR=/tmp/runtime-cursor
mkdir -m 700 -p "$XDG_RUNTIME_DIR"
rm -f "$HOME"/.config/Cursor/*-main.sock "$HOME/.config/Cursor/code.lock"

# --glass opens the Agents window; --classic (or deleting --glass) opens the editor.
# No keyring in here; one would add nothing anyway, as the agent runs as the same user and could read it.
cursor --glass --password-store=basic --force-device-scale-factor=2 /work > "$HOME/.vnc/cursor.log" 2>&1 &

echo "Cursor desktop: connect a VNC viewer to 127.0.0.1:5901 (macOS: open vnc://127.0.0.1:5901), password $pw"
echo "Started without -p 5901? From another terminal: isolagent ports <name> -p 5901 (isolagent ps gives the name)."
echo "Links Cursor opens (the login page) are shown in a window, put on the clipboard and printed here, to open in your host's browser. Later: isolagent exec <name> -- tail -1 /home/cursor/.vnc/opened-urls"
# The Cursor CLI clears the screen when it starts, banner and password with it: wait for Enter
# first, in a terminal. A shell (--shell) leaves the screen alone, and up has no terminal.
if [ -t 0 ] && [ "$1" != "zsh" ] && [ -n "$1" ]; then
    printf 'Press Enter to start %s... ' "$1"; read -r _
fi
exec "$@"
