# A minimal opencode-sandbox flavor: opencode, git and zsh on Debian.
# Copy this directory into your flavors_dir and extend it.
# Build: isolagent image build <flavors_dir>/opencode-sandbox

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        git \
        unzip \
        zsh \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8

# isolagent runs the agent as this user; it must exist and not be root.
RUN useradd -m -s /bin/zsh opencode

USER opencode
WORKDIR /home/opencode

# opencode (official installer, into ~/.opencode/bin). The installer asks
# api.github.com for "latest", which rate-limits anonymous callers; resolve the
# tag from the releases redirect instead. Build time has network access; the
# sandbox later reaches only what isolagent.toml allows.
RUN ver=$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/anomalyco/opencode/releases/latest | sed 's#.*/tag/v##') \
    && curl -fsSL https://opencode.ai/install | bash -s -- --version "$ver"

# Git over HTTPS with $GH_TOKEN. In the sandbox it's a placeholder: the egress
# gate swaps in your real token on the way to GitHub. SSH-style URLs are
# rewritten, since the sandbox has no SSH keys (and no SSH egress).
RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

# opencode's state: isolagent shares the host's state folder in here, so
# sessions survive restarts. Its config dir holds the AGENTS.md the entrypoint writes.
RUN mkdir -p /home/opencode/.local/share/opencode /home/opencode/.config/opencode
ENV PATH="/home/opencode/.opencode/bin:/home/opencode/.local/bin:${PATH}"

COPY --chmod=755 entrypoint.sh /usr/local/bin/entrypoint.sh

WORKDIR /work

# isolagent run passes the agent command as arguments; run --shell passes none,
# so CMD applies.
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["zsh"]
