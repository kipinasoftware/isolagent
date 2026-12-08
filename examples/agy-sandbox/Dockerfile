# A minimal agy-sandbox flavor: Google's Antigravity CLI (agy), git and zsh on Debian.
# Copy this directory into your flavors_dir and extend it.
# Build: isolagent build agy-sandbox

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        git \
        zsh \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8

# isolagent runs the agent as this user; it must exist and not be root.
RUN useradd -m -s /bin/zsh agy

USER agy
WORKDIR /home/agy

# An empty ~/.zshrc: without one, zsh's first-run menu takes over the first `run --shell`.
RUN echo '# isolagent: keeps zsh-newuser-install from running' > /home/agy/.zshrc

# Antigravity CLI (official installer, into ~/.local/bin; amd64 or arm64). Build
# time has network access; the sandbox later reaches only what isolagent.toml allows.
ENV PATH="/home/agy/.local/bin:${PATH}"
RUN curl -fsSL https://antigravity.google/cli/install.sh | bash && agy --version
# The disk is fresh every start and the updater's host isn't allowed: rebuild to update.
ENV AGY_CLI_DISABLE_AUTO_UPDATE=true

# Git over HTTPS with $GH_TOKEN. In the sandbox it's a placeholder: the egress
# gate swaps in your real token on the way to GitHub. SSH-style URLs are
# rewritten, since the sandbox has no SSH keys (and no SSH egress).
RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

# agy's state (login, settings.json, conversations, MCP config) is ~/.gemini:
# isolagent shares the host's state folder in there, so it survives restarts.
# Without a desktop keyring agy keeps secrets in files, some under
# ~/.config/antigravity (plugin-secrets.json), so that points into the state
# folder too, at a subfolder the entrypoint creates.
RUN mkdir -p /home/agy/.gemini /home/agy/.config \
    && ln -s /home/agy/.gemini/antigravity-config /home/agy/.config/antigravity

COPY --chmod=755 entrypoint.sh /usr/local/bin/entrypoint.sh

WORKDIR /work

# isolagent run passes the agent command as arguments; run --shell passes none,
# so CMD applies.
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["zsh"]
