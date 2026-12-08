#!/bin/sh
# ~/.config/antigravity points here (see the Dockerfile). The state folder is
# shared in at start, so the folder can't come with the image.
mkdir -p "$HOME/.gemini/antigravity-config"
exec "$@"
