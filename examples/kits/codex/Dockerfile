# OpenAI's Codex CLI, from npm: list the node kit before this one. Codex runs ps to manage its
# background server, which slim images don't have.
RUN apt-get update && apt-get install -y --no-install-recommends procps \
    && rm -rf /var/lib/apt/lists/*
RUN npm install -g @openai/codex && codex --version
