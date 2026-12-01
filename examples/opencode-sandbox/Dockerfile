# A minimal opencode-sandbox flavor: opencode 2, Node.js, git and zsh on Debian.
# Copy this directory into your flavors_dir and extend it.
# Build: isolagent build opencode-sandbox

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        git \
        unzip \
        zsh \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8

# Node.js 22 (NodeSource), for JS projects and npm-based tooling. Done as
# root, before the switch to the agent user.
RUN curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*

# isolagent runs the agent as this user; it must exist and not be root.
RUN useradd -m -s /bin/zsh opencode

USER opencode
WORKDIR /home/opencode

# An empty ~/.zshrc: without one, zsh's first-run menu takes over the first `run --shell`.
RUN echo '# isolagent: keeps zsh-newuser-install from running' > /home/opencode/.zshrc

# opencode 2 (official installer, into ~/.opencode/bin). opencode.ai/install
# would give opencode 1, a separate line. Build time has network access; the
# sandbox later reaches only what isolagent.toml allows.
RUN curl -fsSL https://opencode.ai/v2/install | bash && "$HOME/.opencode/bin/opencode" --version

# Git over HTTPS with $GH_TOKEN. In the sandbox it's a placeholder: the egress
# gate swaps in your real token on the way to GitHub. SSH-style URLs are
# rewritten, since the sandbox has no SSH keys (and no SSH egress).
RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

# opencode's state: isolagent shares the host's state folder in here, so
# sessions survive restarts. Its config dir holds the AGENTS.md the entrypoint
# writes, and the opencode.json it lists plugins in: a checkout under the state
# folder's plugins/<name>/ is loaded from there, so a private plugin (one the
# image build can't fetch) needs no rebuild to add or update. See entrypoint.sh.
RUN mkdir -p /home/opencode/.local/share/opencode /home/opencode/.config/opencode
ENV PATH="/home/opencode/.opencode/bin:/home/opencode/.local/bin:${PATH}"

COPY --chmod=755 entrypoint.sh /usr/local/bin/entrypoint.sh

WORKDIR /work

# isolagent run passes the agent command as arguments; run --shell passes none,
# so CMD applies.
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["zsh"]
