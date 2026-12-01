# The Cursor IDE inside the sandbox, shown over VNC: the whole editor runs in the VM, so its
# model traffic passes the egress gate too (over Remote-SSH it goes from the host).
# Copy this directory into your flavors_dir. Build: isolagent build cursor-desktop
# Start: isolagent run --flavor cursor-desktop -p 5901   (the Cursor CLI in the terminal; --shell for zsh)
# then connect a VNC viewer to 127.0.0.1:5901 (macOS: open vnc://127.0.0.1:5901) (the password is printed at start).
# The steps: doc/ports-and-editors.md, "The Cursor IDE in the sandbox".

FROM debian:bookworm-slim

# The Cursor .deb asks whether to add its apt repository; the answer is no (it has no gpg here).
ARG DEBIAN_FRONTEND=noninteractive

RUN apt-get update && apt-get install -y --no-install-recommends \
        ca-certificates curl git zsh \
        tigervnc-standalone-server tigervnc-tools openbox xclip x11-utils fonts-dejavu-core \
    && rm -rf /var/lib/apt/lists/*

# The Cursor IDE's Linux .deb, for this image's architecture; apt pulls in Electron's libraries.
RUN arch=$(dpkg --print-architecture | sed 's/amd64/x64/') \
    && curl -fsSL -o /tmp/cursor.deb "https://api2.cursor.sh/updates/download/golden/linux-$arch-deb/cursor/latest" \
    && apt-get update && apt-get install -y --no-install-recommends /tmp/cursor.deb \
    && rm -rf /tmp/cursor.deb /var/lib/apt/lists/* \
    && command -v cursor

# There's no browser in here: links (the login page) are shown in a window, copied and printed, to open on the host.
COPY --chmod=755 xdg-open /usr/local/bin/xdg-open

ENV LANG=C.UTF-8 LC_ALL=C.UTF-8 DISPLAY=:1
RUN useradd -m -s /bin/zsh cursor
USER cursor
WORKDIR /home/cursor

# An empty ~/.zshrc: without one, zsh's first-run menu clears the screen, VNC password and all.
RUN echo '# isolagent: keeps zsh-newuser-install from running' > /home/cursor/.zshrc

# The Cursor CLI too, as in cursor-sandbox: run without --shell starts it (cursor-agent) in the
# terminal, next to the IDE on the VNC screen.
RUN curl -fsSL https://cursor.com/install | bash && "$HOME/.local/bin/cursor-agent" --version
ENV PATH="/home/cursor/.local/bin:${PATH}"

RUN git config --global 'credential.https://github.com.helper' \
        '!f() { echo username=x-access-token; echo "password=$GH_TOKEN"; }; f' \
    && git config --global 'url.https://github.com/.insteadOf' 'git@github.com:' \
    && git config --global init.defaultBranch main

# Cursor's settings, login and extensions go to the state folder (shared in at start), so
# they survive restarts: ~/.config/Cursor (the IDE) and ~/.config/cursor (the CLI's login)
# point there, at subfolders the entrypoint creates.
RUN mkdir -p /home/cursor/.cursor /home/cursor/.config \
    && ln -s /home/cursor/.cursor/desktop-config /home/cursor/.config/Cursor \
    && ln -s /home/cursor/.cursor/config /home/cursor/.config/cursor

# Cursor's window fills the screen, without a title bar; its dialogs keep theirs.
COPY --chown=cursor:cursor openbox-rc.xml /home/cursor/.config/openbox/rc.xml

COPY --chmod=755 entrypoint.sh /usr/local/bin/entrypoint.sh
WORKDIR /work
ENTRYPOINT ["/usr/local/bin/entrypoint.sh"]
CMD ["zsh"]
