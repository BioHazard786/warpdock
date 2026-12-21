# Backups

Two things need backing up: each host's stacks, which the agent does, and the panel's own database, [below](#the-panels-database).

## Stacks

Backups are off until a host has `/etc/warpdock/backup.yaml`. Everything about them is set in that file: the panel can take a backup, run a drill and restore a copy, but it cannot switch backups off, change where they go or delete a copy.

```yaml
schedule:
  window: "02:00-04:00"   # UTC; backups that run daily or less often start in it
  every: 24h
stacks:
  media: { skip: true }
  db: { every: 6h }
destination:              # leave out to keep backups on the host only
  s3:
    endpoint: s3.eu-central-003.backblazeb2.com   # no https://
    bucket: warpdock-prod
    access_key: "..."
    secret_key: "..."
    # region, prefix, and insecure: true for plain http, are optional
  # or: folder: /mnt/nas/warpdock
password: "a long passphrase kept elsewhere"   # encrypts the copies; at least 12 characters
host: prod-1              # what copies are filed under; default: the Docker host's name
keep: { daily: 7, weekly: 4, monthly: 6 }
lock: 30d                 # S3 Object Lock, compliance mode; whole days, 2d or more
drill: { every: 168h }    # leave out to drill only when asked
```

`chmod 600` it: the agent refuses one that others can read. Restart the agent after editing. **Keep the password somewhere that is not this host.** Without it the copies cannot be read, by you or anyone.

What happens:

- **A backup** stops the stack's services that hold data, copies their volumes and folders as a deploy's snapshot does, and starts them again. The upload runs after they are back. It is listed in the stack's History, where **Restore** puts it back like an undo.
- **Copies** are encrypted and deduplicated with [Kopia](https://kopia.io). Deploys' snapshots are uploaded too. The host keeps the data of its newest backup; older ones are downloaded again from the stack's **Backups** tab.
- **A drill** downloads the newest copy and boots it as a throwaway project beside the stack, with no published ports, no proxy labels and no network out, waits for it to be healthy and removes it. It needs room for the copy's data a second time. A stack that needs the outside world or rights from `policy.yaml` to start fails its drill.
- **Alerts** go out when a backup fails, is skipped for lack of disk space or is overdue, and when a drill fails.

A `folder` destination must already exist, and the agent's container needs it mounted: add `-v /mnt/nas/warpdock:/mnt/nas/warpdock` to its command. A folder cannot be locked.

### The bucket

Object Lock is decided when a bucket is created, and `lock` when the agent first writes to it. Try `lock: 2d` in a throwaway bucket first: **compliance locks cannot be lifted by anyone, you included, and you pay for the storage until they end.**

- **AWS S3**: create the bucket with Object Lock enabled (this turns on versioning). Give the key `s3:ListBucket`, `s3:ListBucketVersions`, `s3:GetBucketObjectLockConfiguration`, `s3:GetObject`, `s3:GetObjectVersion`, `s3:PutObject`, `s3:PutObjectRetention` and `s3:DeleteObject`, and **not** `s3:DeleteObjectVersion` or `s3:BypassGovernanceRetention`. Add a lifecycle rule that removes noncurrent versions some days after `lock`, or deleted data is kept forever.
- **Backblaze B2**: create the bucket with Object Lock enabled and use an application key for that bucket only. Set the bucket's lifecycle to drop hidden versions some days after `lock`.
- **MinIO**: `mc mb --with-lock`, and a user whose policy has the same rights as the AWS list.

Other S3 services may accept uploads and not honour Object Lock. Check before you rely on it.

### Restoring on the host, or on a new one

The agent's image restores without a panel. Put the same `backup.yaml` on the host, stop the host's agent if one is running, and:

```bash
docker run --rm -it \
  -v /var/run/docker.sock:/var/run/docker.sock \
  -v /opt/stacks:/opt/stacks -v /var/lib/warpdock:/var/lib/warpdock -v /etc/warpdock:/etc/warpdock:ro \
  ghcr.io/biohazard786/warpdock-agent:latest restore db
```

It shows the plan and asks first, then deploys the newest copy of `db` with the usual health check and rollback. `--list` shows the copies, `--copy <key>` picks one and `--from <host>` narrows them to one host's. The new host's `policy.yaml` applies; if it refuses the stack, the command prints the lines that would allow it.

If copies were deleted with a stolen bucket key, they are hidden and not gone until their lock ends. `--at 2026-12-10T03:00:00Z` reads the bucket as it was at a time before that happened.

## The panel's database

The panel's state is one SQLite file: users, workspaces, hosts, audit log.

```bash
docker compose exec web bun -e "new (require('bun:sqlite').Database)('/data/warpdock.db').run(\"VACUUM INTO '/data/backup.db'\")"
docker compose cp web:/data/backup.db ./warpdock-$(date +%F).db
docker compose exec web rm /data/backup.db
```

To restore:

```bash
docker compose down
docker compose run --rm -T --no-deps web sh -c \
  'rm -f /data/warpdock.db-wal /data/warpdock.db-shm && cat > /data/warpdock.db' < warpdock-2026-01-31.db
docker compose up -d
```

## Known limits

- Object Lock is proven against MinIO. AWS S3 and Backblaze B2 follow the same API but have not been run against real buckets for this release: try `lock: 2d` and a throwaway bucket before relying on a long lock.
- There is no `warpdock-agent backup verify`; a drill is how a copy is proven, and `restore --list` shows whether the password opens the repository.
- A backup's upload progress is in the Backups tab's status, not yet a live log.
- `adopt` and the plan screen do not say when a stack's data is outside what backups cover; the stack's Backups tab lists what is skipped.

