# A minimal cursor-sandbox flavor: the Cursor CLI (cursor-agent), git and zsh on Debian.
# Copy this directory into your flavors_dir and extend it.
# Build: isolagent build cursor-sandbox

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates \
        curl \
        git \
        openssh-server \
        zsh \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8

# isolagent runs the agent as this user; it must exist and not be root.
RUN useradd -m -s /bin/zsh cursor

USER cursor
WORKDIR /home/cursor

# An empty ~/.zshrc: without one, zsh's first-run menu takes over the first `run --shell`.
RUN echo '# isolagent: keeps zsh-newuser-install from running' > /home/cursor/.zshrc

# Cursor CLI (official installer, into ~/.local/bin). Build time has network
# access; the sandbox later reaches only what isolagent.toml allows.
RUN curl -fsSL https://cursor.com/install | bash && "$HOME/.local/bin/cursor-agent" --version

# Git over HTTPS with $GH_TOKEN. In the sandbox it's a placeholder: the egress
# gate swaps in your real token on the way to GitHub. SSH-style URLs are
# rewritten, since the sandbox has no SSH keys (and no SSH egress).
RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

# The Cursor CLI's state: isolagent shares the host's state folder in here, so
# chats and a cursor-agent login survive restarts. On Linux the login goes to
# ~/.config/cursor/auth.json, so that points into the state folder too, at a
# subfolder the entrypoint creates: the CLI chmods the folder, and the share's
# own root refuses that.
RUN mkdir -p /home/cursor/.cursor /home/cursor/.config \
    && ln -s /home/cursor/.cursor/config /home/cursor/.config/cursor
ENV PATH="/home/cursor/.local/bin:${PATH}"

# Editors over SSH (Cursor or VS Code Remote-SSH): the entrypoint starts sshd as
# this user on 127.0.0.1:2222, which isolagent run -p 2222 publishes on the
# host's 127.0.0.1. Put your public key in authorized_keys next to this file.
# The host key is made here, so it changes only when the image is rebuilt.
RUN mkdir -m 700 /home/cursor/.ssh
COPY --chown=cursor:cursor --chmod=600 authorized_keys /home/cursor/.ssh/authorized_keys
RUN ssh-keygen -q -t ed25519 -N '' -f /home/cursor/.ssh/ssh_host_ed25519_key \
    && printf '%s\n' 'ListenAddress 127.0.0.1' 'Port 2222' \
        'HostKey /home/cursor/.ssh/ssh_host_ed25519_key' \
        'PidFile /home/cursor/.ssh/sshd.pid' \
        'AuthorizedKeysFile /home/cursor/.ssh/authorized_keys' \
        'PasswordAuthentication no' 'KbdInteractiveAuthentication no' 'UsePAM no' \
        'PermitUserEnvironment yes' 'AllowTcpForwarding local' 'AllowAgentForwarding no' \
        'Subsystem sftp /usr/lib/openssh/sftp-server' > /home/cursor/.ssh/sshd_config

COPY --chmod=755 entrypoint.sh /usr/local/bin/entrypoint.sh

WORKDIR /work

# isolagent run passes the agent command as arguments; run --shell passes none,
# so CMD applies.
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["zsh"]
