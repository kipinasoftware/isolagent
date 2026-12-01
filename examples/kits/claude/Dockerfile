# Claude Code (native installer, into the user's ~/.local/bin). KIT_USER and KIT_HOME are the
# flavor's user and home; a kit starts as root, so it switches to install as them.
USER ${KIT_USER}
RUN curl -fsSL https://claude.ai/install.sh | bash && "$KIT_HOME/.local/bin/claude" --version
# Its state is the kit's state folder (isolagent.toml), kept on the host across runs.
ENV CLAUDE_CONFIG_DIR=${KIT_HOME}/.claude-data
ENV PATH="${KIT_HOME}/.local/bin:${PATH}"
