# Sandbox image for running opencode isolated from the host.
# opencode only sees what is explicitly mounted in via the Makefile.

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        bat \
        ca-certificates \
        curl \
        fzf \
        git \
        gnupg \
        jq \
        less \
        make \
        openssh-client \
        procps \
        ripgrep \
        unzip \
        vim \
        zip \
        zsh \
    && rm -rf /var/lib/apt/lists/* \
    && ln -s /usr/bin/batcat /usr/local/bin/bat

# The slim image strips /usr/share/doc, where the omz fzf plugin expects these
RUN mkdir -p /usr/share/doc/fzf/examples \
    && curl -fsSL https://raw.githubusercontent.com/junegunn/fzf/0.38.0/shell/key-bindings.zsh \
        -o /usr/share/doc/fzf/examples/key-bindings.zsh \
    && curl -fsSL https://raw.githubusercontent.com/junegunn/fzf/0.38.0/shell/completion.zsh \
        -o /usr/share/doc/fzf/examples/completion.zsh

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8

# GitHub CLI
RUN curl -fsSL https://cli.github.com/packages/githubcli-archive-keyring.gpg \
        -o /usr/share/keyrings/githubcli-archive-keyring.gpg \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/githubcli-archive-keyring.gpg] https://cli.github.com/packages stable main" \
        > /etc/apt/sources.list.d/github-cli.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends gh \
    && rm -rf /var/lib/apt/lists/*

# AWS CLI v2
RUN curl -fsSL "https://awscli.amazonaws.com/awscli-exe-linux-$(uname -m).zip" -o /tmp/awscliv2.zip \
    && unzip -q /tmp/awscliv2.zip -d /tmp \
    && /tmp/aws/install \
    && rm -rf /tmp/aws /tmp/awscliv2.zip

# AWS Session Manager plugin (SSM tunnels)
RUN ARCH=$(dpkg --print-architecture) \
    && if [ "$ARCH" = "arm64" ]; then SSM_ARCH=ubuntu_arm64; else SSM_ARCH=ubuntu_64bit; fi \
    && curl -fsSL "https://s3.amazonaws.com/session-manager-downloads/plugin/latest/${SSM_ARCH}/session-manager-plugin.deb" \
        -o /tmp/session-manager-plugin.deb \
    && dpkg -i /tmp/session-manager-plugin.deb \
    && rm /tmp/session-manager-plugin.deb

# Node.js 22 (for JS projects and npm-based tooling)
RUN curl -fsSL https://deb.nodesource.com/setup_22.x | bash - \
    && apt-get install -y --no-install-recommends nodejs \
    && rm -rf /var/lib/apt/lists/*

# Terraform (HashiCorp apt repo). CHECKPOINT_DISABLE stops the version-check
# call to checkpoint-api.hashicorp.com, which the egress proxy would deny.
# Policy: agents may only run fmt/validate/init and other read-only
# subcommands — apply/plan/destroy etc. are denied in the permission config.
RUN curl -fsSL https://apt.releases.hashicorp.com/gpg \
        | gpg --dearmor -o /usr/share/keyrings/hashicorp-archive-keyring.gpg \
    && echo "deb [arch=$(dpkg --print-architecture) signed-by=/usr/share/keyrings/hashicorp-archive-keyring.gpg] https://apt.releases.hashicorp.com $(. /etc/os-release && echo $VERSION_CODENAME) main" \
        > /etc/apt/sources.list.d/hashicorp.list \
    && apt-get update \
    && apt-get install -y --no-install-recommends terraform \
    && rm -rf /var/lib/apt/lists/*
ENV CHECKPOINT_DISABLE=1

# ponytail: "lazy senior dev" ruleset + /ponytail-* commands
# (https://github.com/DietrichGebert/ponytail). Cloned at build time and
# loaded in place by opencode (plugin path in opencode.json), so it needs no network or
# install state at start; root-owned so the agent cannot edit its own rules.
ARG PONYTAIL_VERSION=v4.13.0
RUN git clone --depth 1 --branch "${PONYTAIL_VERSION}" https://github.com/DietrichGebert/ponytail.git /opt/ponytail \
    && rm -rf /opt/ponytail/.git

RUN useradd -m -s /bin/zsh opencode

USER opencode
WORKDIR /home/opencode

# uv (Python toolchain)
RUN curl -LsSf https://astral.sh/uv/install.sh | sh

# awslogs (CloudWatch Logs CLI)
RUN /home/opencode/.local/bin/uv tool install awslogs

# opencode (official installer, lands in ~/.opencode/bin). The installer
# looks up "latest" via api.github.com, which rate-limits anonymous callers
# (403 -> "Failed to fetch version information"); resolve the tag from the
# releases/latest redirect instead and pass it explicitly.
RUN ver=$(curl -fsSLI -o /dev/null -w '%{url_effective}' https://github.com/anomalyco/opencode/releases/latest | sed 's#.*/tag/v##') \
    && echo "installing opencode v$ver" \
    && curl -fsSL https://opencode.ai/install | bash -s -- --version "$ver"

# Pre-create dirs so mounts/volumes inherit opencode's ownership
RUN mkdir -p /home/opencode/.local/share/opencode \
        /home/opencode/.config/opencode \
        /home/opencode/.aws

# Shell experience: oh-my-zsh + powerlevel10k + the same plugins as the host
RUN git clone --depth 1 https://github.com/ohmyzsh/ohmyzsh.git /home/opencode/.oh-my-zsh \
    && git clone --depth 1 https://github.com/romkatv/powerlevel10k.git /home/opencode/powerlevel10k \
    && git clone --depth 1 https://github.com/zsh-users/zsh-syntax-highlighting.git \
        /home/opencode/.oh-my-zsh/custom/plugins/zsh-syntax-highlighting \
    && git clone --depth 1 https://github.com/zsh-users/zsh-history-substring-search.git \
        /home/opencode/.oh-my-zsh/custom/plugins/zsh-history-substring-search \
    && git clone --depth 1 https://github.com/zsh-users/zsh-completions.git \
        /home/opencode/.oh-my-zsh/custom/plugins/zsh-completions \
    && git clone --depth 1 https://github.com/fdellwing/zsh-bat.git \
        /home/opencode/.oh-my-zsh/custom/plugins/zsh-bat

COPY --chown=opencode:opencode zshrc /home/opencode/.zshrc

# Git via HTTPS with the gh token; rewrite SSH-style URLs so
# git@github.com:org/repo.git clones work without SSH keys
RUN git config --global 'credential.https://github.com.helper' '!gh auth git-credential' \
    && git config --global 'credential.https://gist.github.com.helper' '!gh auth git-credential' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

ENV PATH="/home/opencode/.opencode/bin:/home/opencode/.local/bin:${PATH}"

COPY --chmod=755 entrypoint.sh /usr/local/bin/entrypoint.sh

# Sandbox policy: git write operations denied via opencode's permission config
# (global config; a project opencode.json in /work could override it, see README)
COPY --chown=opencode:opencode opencode.json /home/opencode/.config/opencode/opencode.json
COPY AGENTS.sandbox.md /etc/opencode-sandbox/AGENTS.md

WORKDIR /work

ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["zsh"]
