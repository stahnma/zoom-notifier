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
| `ZOOMNOTIFIER_ENCRYPTION_KEY` | **Must be the existing key** from the Linode config. A different key can't decrypt stored Slack tokens and secrets. |
| `ZOOMNOTIFIER_ADMIN_KEY` | Existing `admin.api_key` |
| `ZOOM_SECRET` | Existing `zoom.webhook_secret` (fallback for accounts without their own secret) |
| `ZOOM_ACCOUNT_ID` | Existing `zoom.account_id` |
| `ZOOM_CLIENT_ID`, `ZOOM_CLIENT_SECRET` | Existing values, if set |
| `SLACK_CLIENT_ID`, `SLACK_CLIENT_SECRET`, `SLACK_SIGNING_SECRET` | Existing Slack app values |
| `BUCKET_NAME`, `AWS_ACCESS_KEY_ID`, `AWS_SECRET_ACCESS_KEY`, `AWS_ENDPOINT_URL_S3`, `AWS_REGION` | Set automatically by `fly storage create` |

## First-time setup and migration from Linode

### 1. Create the app, volume, and bucket

```bash
fly apps create zoom-notifier --org personal
fly volumes create zoom_notifier_data -a zoom-notifier --region iad --size 1 --snapshot-retention 14
fly storage create -a zoom-notifier --name zoom-notifier-backups
```

### 2. Set secrets

Copy values from the Linode's `/etc/zoom-notifier/config.toml` (and
`/etc/sysconfig/zoom-notifier`, which may override them via env). `--stage` saves them
without restarting anything.

```bash
fly secrets set --stage -a zoom-notifier \
  ZOOMNOTIFIER_ENCRYPTION_KEY=... ZOOMNOTIFIER_ADMIN_KEY=... \
  ZOOM_SECRET=... ZOOM_ACCOUNT_ID=... ZOOM_CLIENT_ID=... ZOOM_CLIENT_SECRET=... \
  SLACK_CLIENT_ID=... SLACK_CLIENT_SECRET=... SLACK_SIGNING_SECRET=...
```

### 3. Copy the database onto the volume

On the Linode, stop the service so nothing writes during the copy, then take a
consistent single-file copy (this folds in any WAL):

```bash
sudo systemctl stop zoom-notifier
grep -A2 '^\[database\]' /etc/zoom-notifier/config.toml   # find the DB path
sudo sqlite3 /path/to/zoom-notifier.db ".backup /tmp/zoom-notifier.db"
```

Copy `/tmp/zoom-notifier.db` to your laptop. Keep the original on the Linode
for rollback.

From the repo, start a throwaway machine with the volume attached, upload, and
destroy it:

```bash
fly machine run debian:bookworm-slim -a zoom-notifier --region iad \
  --name db-import -v zoom_notifier_data:/data --detach -- sleep infinity
fly machine list -a zoom-notifier                       # note the db-import ID
fly ssh sftp put zoom-notifier.db /data/zoom-notifier.db -a zoom-notifier --machine <id>
fly machine destroy <id> --force -a zoom-notifier
```

The app runs pending schema migrations on first start. If the database is from
before `000005_zoom_accounts`, that migration converts Zoom credentials into
`zoom_accounts` rows.

### 4. Deploy and verify on the fly.dev hostname

```bash
fly deploy \
  --build-arg VERSION="$(git describe --tags --always)" \
  --build-arg COMMIT="$(git rev-parse --short HEAD)" \
  --build-arg BUILD_DATE="$(date -u +%Y-%m-%dT%H:%M:%SZ)"
fly logs -a zoom-notifier          # migrations, "starting HTTP server", Litestream replicating
curl -s https://zoom-notifier.fly.dev/healthz   # tenants should match the Linode count
```

Check that the startup logs show no decryption errors. If they do, the
encryption key is wrong. Fix the key secret before going further.

### 5. Certificate and DNS (Cloudflare)

```bash
fly certs add zoom.stahnma.us -a zoom-notifier
fly certs show zoom.stahnma.us -a zoom-notifier   # shows the _acme-challenge CNAME
```

In Cloudflare:

1. Add the `_acme-challenge.zoom` CNAME exactly as shown, **DNS only** (grey cloud).
   Wait until `fly certs show` reports the certificate issued.
2. Change `zoom` to `CNAME zoom-notifier.fly.dev`, **Proxied** (orange cloud).
3. Make sure SSL/TLS mode is **Full (strict)**.

Slack and Zoom URLs don't change because the hostname stays the same.

### 6. Verify end to end

- `curl -s https://zoom.stahnma.us/healthz` shows the new commit.
- In the Zoom app's event subscription, re-run **Validate** for the endpoint URL.
- Run `/zoom-notifier status` in Slack.
- Join a test meeting and confirm the notification arrives.

### 7. Turn on CI deploys

```bash
fly tokens create deploy -a zoom-notifier | gh secret set FLY_API_TOKEN --env production
gh variable set FLY_DEPLOY_ENABLED --body true
```

(`gh secret set --env` needs the `production` environment to exist; create it
under repo Settings → Environments, or drop `--env` to make it a repo secret.)

### Rollback

Until the Linode is retired: point Cloudflare's `zoom` record back at the
Linode and `sudo systemctl start zoom-notifier` there. Changes made on Fly after
cutover (new installs, subscriptions) won't be on the Linode copy.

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
