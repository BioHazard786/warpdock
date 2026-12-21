# Security

## Reporting a problem

Please report vulnerabilities privately through GitHub's **Security → Report a vulnerability** on this repository, not in a public issue. Include what an attacker needs (a role, network position, a crafted compose file) and what they get. I aim to answer within a week.

## The model

Whoever controls `docker.sock` controls the host. Most Docker panels hold the socket themselves, so a bug in the panel, a stolen session or a malicious teammate means root on every server it manages. Warpdock is built so the panel **cannot** do that, even when it is fully compromised.

| Component | Holds | Trusted to |
|---|---|---|
| **Agent** (per host) | `docker.sock`, the stacks directory | Enforce the host's policy on every Docker request |
| **`/etc/warpdock/policy.yaml`** | Root-owned on the host | Say what stacks may do. Only the host's admin can change it. |
| **Hub** | Agent connections, the shared database | Route calls to the right agent. Never touches Docker. |
| **Web** | Users, roles, sessions | Decide who may ask for what |

### What a compromised panel can do

With full control of web and the hub, an attacker can do what an editor can, on every connected host, **within each host's policy**: deploy, change or take down stacks, turn on auto-update, undo deploys (putting a stack's data back to an older snapshot, including folders outside the stack directory that the policy grants to that stack alone; what it replaces is snapshotted first, on the host), read their files (including `.env`), link them to a Git repository of its choosing (the same as deploying files it wrote), read logs, and open shells into containers the policy doesn't single out.

### What it cannot do

Every Docker request the agent makes, including those from the Compose library, goes through the **guard**: an in-process proxy in front of the socket. It allows only the endpoints Compose and Warpdock need, and checks create requests against the policy. Unless `policy.yaml` says otherwise for that stack, it refuses:

- privileged containers, added capabilities, devices, GPUs, extra runtimes and security options,
- host network, PID, IPC, UTS, user or cgroup namespaces,
- bind mounts outside the stack's own directory, including through symlinks or the `local` volume driver's options (bind, disks, overlay, proc; only tmpfs, NFS and CIFS volumes may be mounted),
- volumes and networks that belong to another stack, and non-bridge network drivers,
- touching containers, volumes or networks of another stack, or of no stack,
- shells into containers that hold rights the policy granted (`exec: true` lifts that), and copying files in or out of them other than the stack's own volumes and directories and the folders the policy grants it (snapshots need those),
- building images or importing them from a tarball (only pulls by name),
- tagging an image, except pointing a tag back at an image of the same repository when no other stack's container uses that tag, and deleting images other than by ID without `force` (so never one a container uses),
- changing the stack the agent itself runs in.

So the worst a compromised panel can do on a host with the default policy is what any unprivileged container can do. The checks run twice: once at plan time, so the dashboard can explain them, and again in the guard, so skipping the plan changes nothing. The tests include a corpus of escape attempts that must be refused at both points.

`mode: read-only` in the policy turns a host into one the panel can only look at.

### Backups

Where copies go, their password, how long they are kept and their lock are set in `/etc/warpdock/backup.yaml` on the host. No call from the panel changes them or deletes a copy. A compromised panel can take backups (which stops services while they are copied), run drills, download copies to a host and restore them over a stack, from any host that shares the repository; a restore snapshots what it replaces first. API keys can only read a stack's backup status.

With `lock` set on an S3 bucket that has Object Lock, the data of a copy cannot be deleted or overwritten until the lock ends, by the panel, the agent, root on the host or anyone else holding the bucket key. What that does not cover:

- **Hiding is not deleting.** The bucket key can put delete markers over the copies, and Kopia's few unlocked bookkeeping objects can be removed, so the repository can look empty. The data is still there: `warpdock-agent restore --at <time before>` reads it. Someone has to notice and do that before the lock ends.
- **Whoever has `backup.yaml`** has the password and reads every copy in the repository. Root on one host that shares a repository reads the other hosts' copies; give hosts that do not trust each other their own bucket or prefix, password and key. Members limited to some stacks cannot list or download copies for the same reason.
- **Later copies are only as good as the host.** An attacker on the host can make every backup from then on worthless. The lock protects the ones taken before.
- **A folder has no lock**, nor does a bucket without Object Lock. Whoever can write there can delete the copies.
- **The storage account's owner** can close the account.

A drill runs the images and compose file of a copy. It gets no published ports, no network out, no bind mounts outside its own directory and none of the rights `policy.yaml` gives the stack.

### Between workspaces

Every server call resolves the caller's workspace and role on the server. A workspace's hosts are only reachable through that workspace; the web app checks the host belongs to it before calling the hub. Tests cover both.

### Between stacks

A member can be limited to some stacks. The web app checks this on every call, and a test fails if a new function is added without the check. What makes it a boundary for someone who may deploy is the host's default policy: a compose file cannot use another stack's volumes, networks, namespaces, containers or directory. That stops holding for a stack `policy.yaml` gives more rights (the panel marks those), across a network the policy shares between stacks, and for private images the host is logged in to. The limit lives in the panel: unlike the policy, a compromised panel ignores it.

### API keys

A key is its member, narrowed by a scope (`read`, `propose`, `deploy`); it is 32 random bytes, shown once, stored as SHA-256, and dies with the membership. It is used by scripts and CI, so it is treated as more likely to leak than a session: it opens no shell, takes no stack down, and reaches no hosts, members, channels or grants. It signs in without two-factor authentication by design.

Keys get the agent's redacted answers. The values in env files and Compose secret files are hidden, in those files and wherever else they appear, and a key's plan asks no registry about an image, so a file that names an image after a secret leaks nothing. What this does **not** hide:

- secrets typed into `compose.yaml` or any file that is not an env or secret file,
- values shorter than 4 characters, and `true` and `false`,
- a secret a container prints to its log in another form (encoded, split, part of it),
- anything from a **`deploy`** key: whoever can deploy can run a container that prints or sends any file of the stack. Give CI `propose` unless it has to deploy.

The CLI, the GitHub Action and `warpdock mcp` are clients of this API and add no rights of their own. They refuse to send a key over plain HTTP (except to localhost) or along a redirect, and a folder is sent without following symlinks, so a repository cannot make CI upload a file from outside it. The MCP server has no deploy tool, but that is a property of the server, not of the key: an assistant that can also run commands and read its own configuration can use the key directly, so give it a `propose` key.

### Sign-in through OIDC

Optional, one provider. **The provider is trusted with every account whose email it vouches for, the instance admin's included**: whoever can make it issue a token with that verified email gets in, without Warpdock's two-factor code. Use a provider you control or trust, over HTTPS, and one that does not let users claim addresses they do not own. An unverified email neither creates an account nor joins one, and a new account needs a pending invitation.

### Secrets

- Agent tokens are 32 random bytes, shown once, stored as SHA-256. Removing the host revokes the token within 20 seconds.
- Alert channel secrets (bot tokens, webhook URLs) are encrypted in the database with a key derived from `WARPDOCK_INTERNAL_KEY`; the dashboard never sends them back. The hub refuses to post alerts to private, loopback or link-local addresses, checked after DNS.
- Stack files (including `.env`) stay on the host. The dashboard fetches them only for users allowed to deploy, and never stores them. API keys get them with the values hidden (above).
- The hub's internal API needs `WARPDOCK_INTERNAL_KEY` and must not be routed through the proxy.
- Log and shell streams use one-use tickets valid for 30 seconds, and the hub checks the browser's `Origin`.
- Git stacks use a deploy key the agent makes on the host, one per stack. Only its public half leaves the host; the panel never holds Git credentials, and URLs with credentials are refused. The SSH server's key is trusted on first use and a change stops all fetches. A commit's files are read from Git objects, never checked out, so a repository cannot plant symlinks; they then go through the same plan, policy and guard as any deploy.
- Deploy hooks (`POST /hooks/{id}`) are the only unauthenticated-by-session endpoint that changes anything. Each needs its own secret (HMAC of the body, or the token itself), stored sealed; an unknown hook and a bad signature look the same. A valid call can only make the host check the sources the stack already has (its Git branch or its image tags) and, as the hook was made, propose or deploy what it finds. It can never send files or choose images, and everything it deploys passes the same plan, policy, guard and health gate. Calls coalesce, so flooding a hook runs at most one check after the current one.

### Containers

Web and hub run as uid 1000 with a read-only root filesystem, no capabilities and `no-new-privileges`, on localhost ports only. The agent runs as root: it holds the socket (root-equivalent anyway) and writes stack directories owned by whatever the containers chose.

## What this does not protect against

- **A compromised host.** Root on the host can edit the policy and read everything on it.
- **Your images.** A container runs what its image contains. The guard limits its privileges, not its code.
- **Stacks you granted rights to.** A stack with `privileged: true` or `binds: [/]` can take the host; the policy says so when you write it.
- **Secrets in stack files**, from anyone with the deploy right on that workspace.
- **Denial of service by an editor**: they can stop or take down any stack they can see.
