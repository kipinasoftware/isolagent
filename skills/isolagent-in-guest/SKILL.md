---
name: isolagent-in-guest
description: Work inside an Isolagent Linux microVM. Use when an agent in the guest needs to diagnose blocked downloads, read-only mounts, dev-server connectivity, temporary tools, or rootless Docker behavior.
license: Apache-2.0
---

# Work inside an Isolagent VM

Run the project's normal tools as the guest user. Isolagent's supervisor, egress log, and approval
commands are on the host. Gather evidence from inside the VM and tell the user which host command
or project setting is relevant when a fix needs the host.

| Symptom | Check from inside the VM | What to tell the user |
| --- | --- | --- |
| A dependency download fails | Record the failing command, exact destination, and error. Check whether the tool honors `HTTP_PROXY` and `HTTPS_PROXY`. The VM has loopback and a proxy, so a failed direct TCP or DNS probe does not establish an allowlist denial. | Ask the user to run `isolagent egress-log --summary` on the host from the project directory. If the log confirms a needed destination was denied, name the exact hostname and why the project needs it. |
| A folder is read-only or missing | Check `pwd`, identify the mount with `findmnt -T <path>` if available, and check `ISOLAGENT_READ_ONLY`. Work in the project mount (`/work` by default, or its host path with `--same-path`). | Report the path and the access the task needs. Share or mount changes need a new start. |
| A service works in the guest but the host cannot connect | Verify that it responds at the relevant guest loopback port. If the guest instead needs a host service, identify the host port. | For host to guest, give the host-side command `isolagent ports -p <host-port>:<guest-port>`. For guest to host, name the required `tunnel_ports` entry and use `proxy:<port>` for a configured tunnel. |
| A tool or cache disappears after restarting | Check whether it lived on the VM's system disk. Project and agent state mounts persist. Pulled Docker images and files on the system disk are discarded. | Put project-managed dependencies in the project's dependency files. Put OS-level tools that need to be present each run in the flavor Dockerfile and rebuild. |

## Docker and credentials

When the image includes rootless Docker, use the preconfigured `DOCKER_HOST` and `DOCKER_CONFIG`.
Docker pulls, container requests, and downloads in `docker build` still use the host's egress
gate. Credential injection applies only on the guest's regular proxy path. Requests originating
in a container or `docker build` use a separate path without injection.

If `git` works in the guest shell but a private clone fails during `docker build`, check for an
egress denial first. If the host is allowed and the failure is authentication, explain the
container credential boundary. If the workflow permits it, check out the dependency from the
guest shell and pass only the needed files into the build context. Keep tokens out of command
output, Docker build arguments, and image layers.

[VM architecture](https://github.com/kipinasoftware/isolagent/blob/main/doc/how-it-works.md)
· [Ports](https://github.com/kipinasoftware/isolagent/blob/main/doc/ports-and-editors.md)
· [Rootless Docker](https://github.com/kipinasoftware/isolagent/blob/main/doc/flavors.md#docker-inside-the-sandbox)
