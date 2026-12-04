# Host ports: tunnels and publishing

**Tunnels (guest → host).** Ports in `tunnel_ports` (default `55432 63799 44443 8080`, typically SSM
port forwards to databases and caches) are reachable inside the sandbox as `localhost:<port>` or
`proxy:<port>`. No other host port is reachable.

**Publishing (host → guest).** Makes a server in the sandbox reachable from your browser:

```sh
isolagent run -p 3000                          # at start
isolagent ports -p 3000                        # or later, on the running sandbox
isolagent ports                                # list: 127.0.0.1:3000 -> sandbox port 3000
```

```sh
isolagent ports -p 41000-41009                 # a range, the same ports on both sides
isolagent ports -p 8000-8009:3000-3009         # or onto another range of the same length
isolagent ports --rm 3000                      # stop publishing a host port, or a range
```

Published ports listen on `127.0.0.1` only; there's no option to open them to your network. They
close when the sandbox stops, or with `--rm` (connections already open stay until they end). A host port that's already in use is reported, and the sandbox still
starts. A host port in `tunnel_ports` is refused: every sandbox can tunnel to it, so publishing it
would hand this sandbox's server to the others. Publish on another host port (`-p 3001:8080`).

### Editors over SSH: Cursor, VS Code, Copilot

The **Cursor IDE**, **VS Code** and **GitHub Copilot** in VS Code reach the sandbox by Remote-SSH
into `cursor-sandbox`. There is no `copilot-…` flavor. The terminal, file edits and tool commands
run in the VM. Model requests do not: the editor on the host sends them, including any file
contents it attaches, to Cursor or GitHub/Microsoft. The gate cannot log or block that traffic,
and `[vertex]` / `[bedrock]` do not apply. The Cursor CLI in this same sandbox is stricter,
because every connection it opens is allow-listed and logged. Copilot's tools in the sandbox are
not yet checked end to end.

The `cursor-sandbox` example runs an `sshd`, so a desktop editor's Remote-SSH can work inside the
sandbox: its terminal, its agent's commands and its file edits run in the VM, as the non-root user
and under the egress policy. Checked on macOS on 2026-10-30 with Cursor and VS Code 1.129.

1. **Trust your SSH key.** Add your public key to the flavor's `authorized_keys`, in your copy of
   the flavor (not the repository's example):

   ```sh
   cat ~/.ssh/id_ed25519.pub >> ~/isolagent-flavors/cursor-sandbox/authorized_keys
   ```

   No key yet? `ssh-keygen -t ed25519` makes one. Only the public half (`.pub`) goes into the
   flavor; the private key stays on your machine. Leave the file without a key, and `sshd` doesn't
   start.
2. **Allow the editor's download.** Uncomment its hosts in the flavor's `isolagent.toml`
   (`downloads.cursor.com` for Cursor).
3. **Build:** `isolagent build cursor-sandbox`. The build copies
   `authorized_keys` into the image and makes the sandbox's own SSH host key, so changing either
   means building again.
4. **Start the sandbox with the port published:** `isolagent run --flavor cursor-sandbox -p 2222`
   (or add `--shell`). The sandbox lives as long as that terminal session does.
5. **Connect:** in the editor, "Remote-SSH: Connect to Host…", type `cursor@127.0.0.1:2222`, accept
   the host key, and open `/work`. VS Code may ask which SSH config file to save the host in; the
   first one (`~/.ssh/config`) is fine.

The editor uses your usual SSH setup: your default key or ssh-agent. For a key with another name,
add a host to `~/.ssh/config` and connect to `isolagent` instead:

```
Host isolagent
  HostName 127.0.0.1
  Port 2222
  User cursor
  IdentityFile ~/.ssh/my_other_key
  ForwardAgent no
```

**Keep the editor from reaching back into your Mac.** A Remote-SSH session is a channel from the
sandbox to your host, and two of its defaults widen it:

- **SSH agent forwarding.** With it, anything in the sandbox can use your host's SSH keys for as
  long as the editor is connected: push to your repositories, log in to your servers. Connect
  through a host entry with `ForwardAgent no` (above) rather than `cursor@127.0.0.1:2222`, so a
  `ForwardAgent yes` under `Host *` doesn't apply, and in VS Code also set
  `"remote.SSH.enableAgentForwarding": false`, which is on by default. Setting it in the sandbox's
  `sshd_config` isn't enough: `sshd` runs as the same user as the agent, which can restart it.
- **Automatic port forwarding.** The editor forwards ports that programs in the sandbox listen on
  to your host's `127.0.0.1`, without asking. Set `"remote.autoForwardPorts": false` in the
  editor's user settings, and forward a port by hand when you want one.

Neither setting has been checked in Cursor yet; it's a fork of VS Code and should read the same names, but its Remote-SSH extension is
its own, so check after an update that agent forwarding is still off: `ssh-add -l` in the
sandbox's terminal should fail.

After a rebuild, SSH warns that the host key changed (the build made a new one). Forget the old one
with `ssh-keygen -R "[127.0.0.1]:2222"` and connect again.

How it fits together:

- `sshd` runs as the image user on the guest's `127.0.0.1:2222`, and `-p` publishes it on the
  host's `127.0.0.1` only. Password logins are off. The host key is made at build time, so it
  changes only when the image is rebuilt (expect a host-key warning then).
- An SSH session doesn't get the agent's environment, so the entrypoint hands it to `sshd`
  (`~/.ssh/environment`): the proxy, the CA and the placeholders, as in `exec`.
- The editor's server goes to `~/.cursor-server` or `~/.vscode-server`, which point into the
  state folder: it's downloaded on the first connect and after an editor update, not at every
  start. After a sandbox restart, both editors reconnected with no download.
- Cursor's server download is one host (`downloads.cursor.com`); VS Code's is three. VS Code's
  telemetry (`mobile.events.data.microsoft.com`) and a probe of `169.254.169.254` are denied, harmlessly.

**What the sandbox doesn't cover.** The editor's model traffic, and the file contents it sends as
context, go from the editor on your host to Cursor (or GitHub/Microsoft) under your subscription.
The gate never sees them, and `[vertex]`/`[bedrock]` don't apply. Only tool execution is isolated,
so this is a weaker guarantee than an agent CLI in the sandbox, whose traffic all passes the gate.
A git write policy in an agent's managed settings doesn't reach the editor either; it would have to
be re-expressed in the editor's own settings.

Not yet checked: sessions of many hours through the port forwarder, and VS Code's own agent
(Copilot) running tools in the sandbox.

### The Cursor IDE in the sandbox

The `cursor-desktop` example runs the whole Cursor IDE in the VM and shows it over VNC, so its model
traffic and the file context it sends pass the egress gate too: what Remote-SSH can't cover. The
price is a remote screen: software rendering and some lag. Checked on macOS on 2026-12-01 with
Cursor 3.32 and macOS Screen Sharing, and on Linux x86_64 (Omarchy, TigerVNC) the same day.

1. **Build:** `isolagent build cursor-desktop` (a few minutes).
2. **Start** in the project: `isolagent run --flavor cursor-desktop -p 5901`. The terminal gets the
   Cursor CLI (`cursor-agent`), as in `cursor-sandbox`; add `--shell` for a plain shell instead.
   `-p 5901` publishes the screen; if you left it out, `isolagent ports <name> -p 5901` adds it to the
   running sandbox. It prints a VNC password, new at every start; if you can't find it,
   `isolagent ps` gives the sandbox's name and `isolagent exec <name> -- cat /home/cursor/.vnc/password`
   prints it; the CLI waits for Enter, so the password stays on screen until then. The sandbox
   lives as long as that terminal session does.
3. **Connect:** on macOS `open vnc://127.0.0.1:5901` (Screen Sharing is built into macOS; nothing
   to install); on Linux a VNC viewer, e.g. TigerVNC's `vncviewer 127.0.0.1:5901`. Type the password.
   "Connection refused" means the port isn't published (see step 2), not a wrong password. TigerVNC's
   `-passwd <file>` wants the encoded file, not the password itself:
   `isolagent exec <name> -- cat /home/cursor/.vnc/passwd > ~/.vnc-isolagent`, again after each start.
4. **Log in:** clicking Log In opens the login page in your host's browser (the flavor lists
   `.cursor.com` in `open_urls`, see [Links](#links-opening-them-in-the-hosts-browser)); log in
   there, and Cursor picks the login up. If the link can't be opened (an isolagent older than
   that, or two clicks within 2 s), it's put on the clipboard and printed on that terminal instead,
   to open by hand. Clicking Log In again makes a new link
   and only the newest works; `isolagent exec <name> -- tail -1 /home/cursor/.vnc/opened-urls`
   prints it. It's kept in the flavor's state folder, so later starts and other projects
   are already logged in.

How it fits together:

- TigerVNC's `Xvnc` serves the display on the guest's `127.0.0.1:5901`, and `-p` publishes it on the
  host's `127.0.0.1` only. The screen is 2560×1600 and Cursor draws at twice the scale, so it stays
  sharp on a Retina display; change both in `entrypoint.sh` for another size.
- Cursor's settings, extensions and login go to the state folder (`~/.config/Cursor` points there),
  with secrets stored without a keyring (`--password-store=basic`). A keyring in the VM would
  protect nothing from the agent, which runs as the same user; on the host, the state folder holds
  the login as the Cursor CLI flavor's does.
- The clipboard is shared with the Mac over VNC, in both directions, when Screen Sharing's shared
  clipboard is on (Edit menu). The login link reaching the Mac's clipboard is checked only inside
  the sandbox so far.
- Cursor opens in its Agents window (`cursor --glass` in `entrypoint.sh`); the **IDE** button
  switches to the editor. Drop `--glass` to start in the editor instead.
- Cursor's own Chromium sandbox stays on.

Limits: the state folder is per flavor, so two `cursor-desktop` sandboxes running at once share one
Cursor profile; run one at a time. Cursor is updated by rebuilding the image, which installs the newest `.deb`.

### Links: opening them in the host's browser

The sandbox has no browser, so a program that opens a link (a login page) can't. A sandbox whose
image has a current agentd (build it again after upgrading isolagent) gets
`/usr/local/bin/isolagent-open`, `BROWSER` set to it, and `xdg-open` pointing at it unless the image
has its own. It sends the link to the host, which opens it in your default browser (`open` on macOS,
`xdg-open` on Linux).

A link opens **in the browser you are logged in to**, so it acts with your session, not the
sandbox's: a link like `https://github.com/login/oauth/authorize?...` can approve something
without asking. The egress allow list isn't a limit for that (`github.com` is in nearly every
flavor's, and `isolagent allow` adds to it), so this is **off until a flavor turns it on**, with its
own list:

```toml
# the flavor's isolagent.toml
open_urls = [".cursor.com"]    # hosts whose links may open in the host's browser
```

A link opens only when all of these hold:

- its host is in the flavor's `open_urls`, and also allowed by the egress rules;
- it is `https://`, with no user name or password and the default port;
- it isn't a repeat or too soon after the last one: the same link within 10 s is opened once, and
  other links are at least 2 s apart.

`open_urls` is read when the sandbox starts, and only from one of your flavors: a project's
`.isolagent.toml`, or a flavor in the project, can't set it, since the agent writes those. Every
request, opened or refused, is in the sandbox's egress log as `open-url OPEN`, `SKIP`, `DENY` or
`FAIL` (a password in a link is left out). A refusal is printed by `isolagent-open`, which exits 1,
so a program can fall back (the `cursor-desktop` flavor prints the link and puts it on the
clipboard). With no desktop session on the host the request fails with the opener's error. Add only
the hosts a flavor needs, such as its login page.
