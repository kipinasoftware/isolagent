# Build with isolagent build pi-sandbox.
FROM node:24-bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates git ripgrep fd-find zsh \
    && rm -rf /var/lib/apt/lists/* \
    && ln -s /usr/bin/fdfind /usr/local/bin/fd

ARG PI_VERSION=0.85.1
RUN npm install -g --no-audit --no-fund @earendil-works/pi-coding-agent@${PI_VERSION} \
    && pi --version && npm cache clean --force

# Reuse the Node image's non-root account so isolagent can align its uid.
RUN usermod -l pi -d /home/pi -m -s /bin/zsh node && groupmod -n pi node

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8
USER pi
WORKDIR /home/pi
RUN mkdir -p .pi/agent && touch .zshrc

# Git over HTTPS with $GH_TOKEN. In the sandbox it's a placeholder: the egress
# gate swaps in your real token on the way to GitHub. SSH-style URLs are
# rewritten, since the sandbox has no SSH keys (and no SSH egress).
RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

WORKDIR /work
CMD ["zsh"]
