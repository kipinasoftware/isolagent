# An agent-neutral flavor: a plain base, and every tool and agent comes from a kit (isolagent.toml).
# Its name doesn't start with an agent (claude-, opencode-, cursor-), so the user is "agent".
# Build: isolagent build multi-sandbox

FROM debian:bookworm-slim

RUN apt-get update && apt-get install -y --no-install-recommends ca-certificates curl git zsh \
    && rm -rf /var/lib/apt/lists/*

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8

RUN useradd -m -s /bin/zsh agent
USER agent
WORKDIR /home/agent

# An empty ~/.zshrc: without one, zsh's first-run menu takes over the first `run --shell`.
RUN echo '# isolagent: keeps zsh-newuser-install from running' > /home/agent/.zshrc

# Git over HTTPS with $GH_TOKEN, a placeholder the egress gate swaps for your token on the way to GitHub.
RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

WORKDIR /work

# No ENTRYPOINT needed: the kits' start.sh scripts run before the agent by themselves.
CMD ["zsh"]
