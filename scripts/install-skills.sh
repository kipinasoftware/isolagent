#!/bin/sh
set -eu

case "${1:-}" in
    -h|--help)
        cat <<'EOF'
Usage: install-skills.sh [skills add options]

Run from the project where the skills should be available. The installer lets
you select the bundled skills and the coding assistants that should load them.

  --list                           List the bundled skills without installing
  --skill isolagent-run            Select a skill by name
  -a, --agent codex                Select a coding assistant
  -g, --global                     Install across projects on the host

For an assistant in the VM, run from the project root on the host with
--skill isolagent-in-guest --copy and choose the assistant you use in the VM.

Requires npx. See https://github.com/vercel-labs/skills for supported assistants.
EOF
        exit 0
        ;;
esac

if ! command -v npx >/dev/null 2>&1; then
    echo "install-skills: npx is needed for automatic installation. You can also copy the bundled skills into your assistant's skills directory." >&2
    exit 1
fi

repo_dir=$(CDPATH='' cd "$(dirname "$0")/.." && pwd)
exec npx skills add "$repo_dir" "$@"
