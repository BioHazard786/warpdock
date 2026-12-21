# Upgrading

## The order

1. **Back up.** The panel's database ([how](backups.md#the-panels-database)); stacks are already covered if backups are on.
2. **Panel first**, hub and web together:

   ```bash
   docker compose pull && docker compose up -d
   ```

   Web migrates the database when it starts and the hub waits for it.
3. **Then each host's agent**: `docker pull ghcr.io/biohazard786/warpdock-agent:<version>` and recreate the container with the command you started it with. Containers it manages keep running while it is down.

Pin a version tag (`WARPDOCK_VERSION=v0.6.0` in `.env`) rather than `latest`, so an update is a decision.

## Version skew

The panel works with agents of its own minor release and the one before: a panel at v0.6 serves agents at v0.5 and v0.6. An older agent keeps working for what it knows. The host card says "older than the panel", and a feature the agent lacks says "update this host's agent" instead of failing. A newer agent than the panel is told too: update the panel first. **No host is ever locked out for its version**, because the agent is the only way to update it.

Which release added each agent method is in [the protocol](../protocol/PROTOCOL.md#methods) (the *Since* column).

## What is stored, and what a downgrade does

- The panel's database is migrated forward when web starts. **A web app refuses to start on a database a newer release migrated**, rather than run against a schema it does not know.
- The agent's state (`/var/lib/warpdock`: history, snapshots, update state, Git state, proposals, backup state) has a number in `/var/lib/warpdock/format`. An agent that finds a **newer** number refuses to start and changes nothing. An install from before the number existed is format 1, the format of v0.1 to v0.6. Releases so far only added optional fields, so no upgrade step has been needed yet.
- The hub refuses to start when the database lacks a table or column it uses, and says which.

## Rolling back

To go back one release: restore the database backup you took in step 1, run the old images, and run the old agents. The agent's state stays readable by an older agent as long as `format` has not changed (it has not so far). If a release bumps `format`, its notes below say how to go back.

## Release notes

| Release | Database | Agent state | Needs your action |
|---|---|---|---|
| v0.6 | none | `format` file added (1) | none |
| v0.5 | none | backup state, `DataDir/drills` | none; backups stay off until `/etc/warpdock/backup.yaml` exists |
| v0.4 | `0003_grants`, `0004_api_keys` | outside-data snapshots | stacks that write folders outside their directory need those folders in `policy.yaml` `binds` to be snapshotted |
| v0.3 | `0002_hooks` | Git state, proposals | none |
| v0.2 | `0001_…` | history, snapshots, update state | none |
| v0.1 | `0000_init` | | |

These rows are checked, not just written: `make test-upgrade` starts the current code on state written by each earlier release's own agent and database (see [development](development.md#upgrade-tests)).
