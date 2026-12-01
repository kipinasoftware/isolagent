# A minimal claude-sandbox flavor: Claude Code, git and zsh on Debian.
# Copy this directory into your flavors_dir and extend it.
# Build: isolagent build claude-sandbox

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        git \
        zsh \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8

# isolagent runs the agent as this user; it must exist and not be root.
RUN useradd -m -s /bin/zsh claude

USER claude
WORKDIR /home/claude

# An empty ~/.zshrc: without one, zsh's first-run menu takes over the first `run --shell`.
RUN echo '# isolagent: keeps zsh-newuser-install from running' > /home/claude/.zshrc

# Claude Code (native installer, into ~/.local/bin). Build time has network
# access; the sandbox later reaches only what isolagent.toml allows.
RUN curl -fsSL https://claude.ai/install.sh | bash && "$HOME/.local/bin/claude" --version

# Git over HTTPS with $GH_TOKEN. In the sandbox it's a placeholder: the egress
# gate swaps in your real token on the way to GitHub. SSH-style URLs are
# rewritten, since the sandbox has no SSH keys (and no SSH egress).
RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

# Claude Code's state: isolagent shares the Mac's state folder in here, so the
# login and sessions survive restarts.
RUN mkdir -p /home/claude/.claude-data
ENV CLAUDE_CONFIG_DIR=/home/claude/.claude-data
ENV PATH="/home/claude/.local/bin:${PATH}"

COPY --chmod=755 entrypoint.sh /usr/local/bin/entrypoint.sh

WORKDIR /work

# isolagent run passes the agent command as arguments; run -shell passes none,
# so CMD applies.
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["zsh"]
