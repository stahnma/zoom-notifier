# Deploying on Fly.io

Production runs as the Fly app `zoom-notifier` in `iad`, served as
`https://zoom.stahnma.us` through Cloudflare (proxied, SSL "Full (strict)").

## Layout

- **One machine, one volume.** SQLite lives at `/data/zoom-notifier.db` on the
  `zoom_notifier_data` volume. Don't scale past one machine: SQLite and the
  in-process Zoom token cache assume a single instance.
- **Litestream** (`deploy/litestream.yml`) replicates every write to a Tigris
  bucket and keeps 7 days of snapshots. On boot, `deploy/entrypoint.sh` restores
  from Tigris only if the volume has no database (for example a new or lost
  volume). Fly volume snapshots (14 days) are a second line of defense.
- **Config** comes from env vars: non-secret ones in `fly.toml` `[env]`,
  secrets via `fly secrets`. There's no config file in the image.
- **Client IP**: `ZOOMNOTIFIER_CLIENT_IP_HEADER=CF-Connecting-IP`, so the webhook
  rate limiter sees real clients instead of Cloudflare/Fly proxies.
- **CI**: `.github/workflows/deploy.yml` deploys on every push to `main` once the
  repo variable `FLY_DEPLOY_ENABLED` is `true`. It passes only when
  `https://zoom.stahnma.us/healthz` reports the commit it just deployed.

## Secrets

| Secret | Source |
|---|---|
| `ZOOMNOTIFIER_ENCRYPTION_KEY` | If the old host has `database.encryption_key`, use **exactly that key**: a different one can't decrypt stored Slack tokens and secrets. If it has none (secrets are plaintext), generate a new one with `openssl rand -hex 32`; the app encrypts the plaintext rows in place on first boot. Either way, save it in a password manager. |
| `ZOOMNOTIFIER_ADMIN_KEY` | Existing `admin.api_key` |
| `ZOOM_SECRET` | Existing `zoom.webhook_secret` (fallback for accounts without their own secret) |
| `ZOOM_ACCOUNT_ID` | Existing `zoom.account_id` |
| `ZOOM_CLIENT_ID`, `ZOOM_CLIENT_SECRET` | Existing values, if set |
| `SLACK_CLIENT_ID`, `SLACK_CLIENT_SECRET`, `SLACK_SIGNING_SECRET` | Existing Slack app values |
| `BUCKET_NAME`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_ENDPOINT_URL_S3`, `AWS_REGION` | Set automatically by `fly storage create` |

To read a secret back later (for example to save it): `fly ssh console -a zoom-notifier -C 'printenv ZOOMNOTIFIER_ENCRYPTION_KEY'`.

## First-time setup and migration from an existing host

This is the procedure used for the December 2026 move. The old host was a
machine that ran the binary from a working directory (`config.toml` and
`zoom-notifier.db` next to it) and was reachable through a **Cloudflare
Tunnel**. A systemd install with `/etc/zoom-notifier/config.toml` and a plain DNS
record works the same way. The differences are called out below.

### 1. Find what the old host is actually running

```bash
systemctl cat zoom-notifier            # WorkingDirectory / ExecStart / EnvironmentFile
curl -s localhost:8888/healthz         # commit and tenant count, to compare later
sudo cat /proc/$(pgrep -f zoom-notifier)/environ | tr '\0' '\n' | cut -d= -f1   # env overrides (names only)
```

Config lives in `config.toml` next to the binary, or in `/etc/zoom-notifier/config.toml`.
An `EnvironmentFile` or process environment can override it. Note whether
`[database] encryption_key` is set, because that decides how you set
`ZOOMNOTIFIER_ENCRYPTION_KEY`.

### 2. Create the app, volume, and bucket

```bash
fly apps create zoom-notifier --org personal
fly volumes create zoom_notifier_data -a zoom-notifier --region iad --size 1 --snapshot-retention 14
fly storage create -a zoom-notifier --name zoom-notifier-backups
```

### 3. Set secrets

`--stage` saves them without restarting anything. Prefer piping
(`... | fly secrets import --stage -a zoom-notifier`, one `NAME=value` per
line) so values never land in shell history or a terminal log.

```bash
fly secrets set --stage -a zoom-notifier \
  ZOOMNOTIFIER_ENCRYPTION_KEY=... ZOOMNOTIFIER_ADMIN_KEY=... \
  ZOOM_SECRET=... ZOOM_ACCOUNT_ID=... ZOOM_CLIENT_ID=... ZOOM_CLIENT_SECRET=... \
  SLACK_CLIENT_ID=... SLACK_CLIENT_SECRET=... SLACK_SIGNING_SECRET=...
```

### 4. Copy the database (seconds of downtime, not minutes)

The database runs in WAL mode, so recent writes may still be in
`zoom-notifier.db-wal`. A **clean stop** checkpoints the WAL into the main file.
Stop, copy, and start the old service again right away. It keeps serving until
DNS moves. The only thing lost is configuration changed on the old host after the
copy (new subscriptions, filters, admins). Meeting state corrects itself.

```bash
# on the old host (adjust the directory)
sudo systemctl stop zoom-notifier
ls -la /path/to/zoom-notifier.db*     # after a clean stop, normally only the .db is left
tar cf - -C /path/to zoom-notifier.db zoom-notifier.db-wal zoom-notifier.db-shm 2>/dev/null > /tmp/db.tar
sudo systemctl start zoom-notifier
```

If the old host has `sqlite3`, `sqlite3 zoom-notifier.db ".backup /tmp/zoom-notifier.db"`
gives a consistent single file without stopping at all.

Copy the files to your laptop and check them there:

```bash
sqlite3 zoom-notifier.db "PRAGMA wal_checkpoint(TRUNCATE); PRAGMA integrity_check;
  select version, dirty from schema_migrations; select count(*) from tenants;"
```

Expect `ok`, a clean (non-dirty) schema version, and the tenant count from step 1.
Upload only the single `.db` file.

### 5. Rehearse the first boot locally

Before touching Fly, run the image against a **copy** of the database with a
throwaway encryption key. This catches migration or encryption problems on
real data:

```bash
docker build --platform linux/amd64 -t zoom-notifier:test .
mkdir -p /tmp/rehearsal && cp zoom-notifier.db /tmp/rehearsal/
docker run --rm --platform linux/amd64 -p 18081:8080 -v /tmp/rehearsal:/data \
  -e ZOOM_SECRET=x -e ZOOM_ACCOUNT_ID=x -e SLACK_CLIENT_ID=x -e SLACK_CLIENT_SECRET=x \
  -e SLACK_SIGNING_SECRET=x -e ZOOMNOTIFIER_ADMIN_KEY=rehearsal \
  -e ZOOMNOTIFIER_ENCRYPTION_KEY=$(openssl rand -hex 32) zoom-notifier:test
curl -s localhost:18081/healthz      # tenant count should match
```

Without `BUCKET_NAME` the entrypoint skips Litestream, which is what you want here.

### 6. Put the database on the volume

Start a throwaway machine with the volume attached, upload, verify, and destroy it:

```bash
fly machine run debian:bookworm-slim -a zoom-notifier --region iad \
  --name db-import -v zoom_notifier_data:/data --detach -- sleep infinity
fly ssh sftp put zoom-notifier.db /data/zoom-notifier.db -a zoom-notifier --machine <id>
fly ssh console -a zoom-notifier --machine <id> -C "sha256sum /data/zoom-notifier.db"   # compare with local
fly machine destroy <id> --force -a zoom-notifier
```

**If `fly machine run` fails** with `insufficient resources to create new machine
with existing volume`, the host that holds the volume is full. While the volume
is still empty, create a new one (it lands on another host) and **destroy the
old one**. Keep only one volume named `zoom_notifier_data`, or `fly deploy` may
attach the wrong one:

```bash
fly volumes create zoom_notifier_data -a zoom-notifier --region iad --size 1 --snapshot-retention 14 --yes
fly volumes destroy <old-volume-id> -a zoom-notifier --yes
```

The app runs pending schema migrations on first start. If the database is from
before `000005_zoom_accounts`, that migration converts Zoom credentials into
`zoom_accounts` rows.

### 7. Deploy and verify on the fly.dev hostname

```bash
fly deploy \
  --build-arg VERSION="$(git describe --tags --always)" \
  --build-arg COMMIT="$(git rev-parse --short HEAD)" \
  --build-arg BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
fly logs -a zoom-notifier          # migrations, "starting HTTP server", Litestream replicating
curl -s https://zoom-notifier.fly.dev/healthz   # tenant count should match step 1
```

In the logs, expect "database already exists, skipping" (Litestream found the
uploaded DB). Expect "encrypted existing plaintext secrets" if the old DB had no
key. **Decryption errors** mean the encryption key is wrong. Fix the secret
before going further.

### 8. Certificate and DNS (Cloudflare)

```bash
fly certs add zoom.stahnma.us -a zoom-notifier
fly certs setup zoom.stahnma.us -a zoom-notifier   # lists every record Fly wants
```

Behind Cloudflare's proxy, Fly needs **both** of these before it can issue the
certificate:

1. `CNAME _acme-challenge.zoom` → the `...flydns.net` target shown, **DNS only** (grey cloud)
2. `TXT _fly-ownership.zoom` → the `app-...` value shown

Wait for `fly certs check zoom.stahnma.us -a zoom-notifier` to report the
certificate issued. Then test the origin directly, exactly as Cloudflare will see it:

```bash
curl -s --resolve zoom.stahnma.us:443:<fly-ipv4> https://zoom.stahnma.us/healthz
```

Then switch traffic:

1. **Note the current `zoom` record for rollback.** With a tunnel it's a CNAME to
   `<tunnel-id>.cfargotunnel.com`. Putting it in the new record's comment works well.
2. Change `zoom` to `CNAME <id>.zoom-notifier.fly.dev` (from `fly certs setup`), **Proxied**.
3. SSL must be **Full (strict)** for this hostname. If the zone uses another mode
   for other sites, add a **Configuration Rule** (`http.host eq "zoom.stahnma.us"` → SSL Full (strict))
   rather than changing the whole zone.

Slack and Zoom URLs don't change because the hostname stays the same. Watch the
old host's logs. Traffic stops within a minute or so. Then stop its service but
leave it installed for rollback.

### 9. Verify end to end

- `curl -s https://zoom.stahnma.us/healthz` shows the new commit.
- In the Zoom app's event subscription, re-run **Validate** for the endpoint URL.
- Run `/zoom-notifier status` in Slack.
- Join a test meeting and confirm the notification arrives.

### 10. Turn on CI deploys

```bash
gh api -X PUT repos/<owner>/zoom-notifier/environments/production
fly tokens create deploy -a zoom-notifier | gh secret set FLY_API_TOKEN --env production
gh variable set FLY_DEPLOY_ENABLED --body true
```

From then on every merge to `main` deploys, and the job only passes once
`https://zoom.stahnma.us/healthz` reports the merged commit.

### Rollback

Until the old host is retired: point the `zoom` record back at the old target
(for a tunnel, the `cfargotunnel.com` CNAME, proxied, or
`cloudflared tunnel route dns <tunnel> zoom.stahnma.us`) and start the old
service. Changes made on Fly after cutover (new installs, subscriptions) won't
be on the old host's copy.

When retiring the old host, remember that its database may hold secrets in
**plaintext** if it never had an encryption key. Delete it, don't just leave it.

## Operations

```bash
fly ssh console -a zoom-notifier                        # shell; sqlite3 is installed
fly ssh console -a zoom-notifier -C "litestream ltx -config /etc/litestream.yml /data/zoom-notifier.db"
fly volumes snapshots list <volume-id>
```

**Restore from Tigris:** stop the machine, then either destroy the volume and
create an empty one (the entrypoint restores on boot), or run `litestream
restore -config /etc/litestream.yml -o /data/restored.db /data/zoom-notifier.db`
(add `-timestamp` for point-in-time) from a console and swap the files while the
app is stopped.
