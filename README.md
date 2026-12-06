# zoom-notifier

Multi-tenant service that receives Zoom webhook events and dispatches notifications to Slack channels and/or IRC. Includes a native Slack app with slash commands, interactive modals, and a spec-first REST API.

## Screenshots

Join/leave notifications posted to a subscribed Slack channel:

![Zoom join notifications in Slack](docs/output.png)

`/zoom-notifier status` showing active meetings and participants:

![Status command output](docs/status.png)

## Features

- **Multi-tenant**: Multiple Slack workspaces (and IRC-only tenants), each with their own subscriptions and settings. A tenant links to one Zoom account; several tenants may share an account and see the same meetings
- **Slack App**: OAuth install flow, slash commands with signing secret verification, interactive modals for admin tasks
- **Meeting Links**: Optional clickable join links with passcodes via Zoom Server-to-Server OAuth API
- **Meeting Filters**: Only notify on matching meeting topics (case-insensitive substring match)
- **Notification Settings**: Tenant-wide defaults for message suffix and meeting links, with per-filter overrides
- **Setup Wizard**: Web-based first-run wizard guides you through Zoom and Slack app configuration
- **Per-Tenant Setup**: Each workspace configures its own Zoom account via a web form
- **REST API**: Full CRUD for tenants, subscriptions, filters, and credentials with Swagger UI docs
- **IRC Relay**: Per-tenant IRC notification support with TLS
- **Meeting State**: Tracks active meetings and participants in SQLite
- **Observability**: Prometheus metrics, structured JSON logging, request logging, liveness/readiness probes
- **Rate Limiting**: Per-IP rate limiting on webhook endpoint (10 req/s sustained, burst of 50); proxy-aware via `server.client_ip_header`

## Quick Start

### Build

```bash
make build
```

Requires Go 1.25+. No C compiler needed (pure Go SQLite via `modernc.org/sqlite`).

### Configure (Setup Wizard)

Run the binary with no config file — a web-based setup wizard launches automatically:

```bash
./zoom-notifier
# => No configuration found. Setup wizard available at http://localhost:8888/setup
```

The wizard walks you through:
1. Setting your server's public URL
2. Creating a Zoom Server-to-Server OAuth app (Account ID, webhook secret, optional API credentials)
3. Creating a Slack app (via pre-built manifest link) and entering credentials
4. Advanced settings (host, port, database path, log level, admin API key, database encryption key)

On completion it writes a `config.toml` file. Restart to apply.

For headless servers, use `--setup-listen 0.0.0.0:8888` to expose the wizard on all interfaces.

### Configure (Manual)

Create a config file directly:

```toml
[server]
port = 8888
host = "0.0.0.0"
url = "https://zoom.example.com"           # public URL for OAuth redirects
# client_ip_header = "CF-Connecting-IP"     # real client IP from a trusted proxy (see below)

[database]
path = "./zoom-notifier.db"
# Encrypts Slack tokens, API keys, and Zoom/IRC secrets at rest (AES-256-GCM).
# Generate with: openssl rand -hex 32   (or ZOOMNOTIFIER_ENCRYPTION_KEY env var)
# Back it up — without it, stored secrets cannot be recovered.
encryption_key = "64-hex-chars"

[zoom]
webhook_secret = "your-zoom-secret-token"   # or ZOOM_SECRET env var
account_id = "your-zoom-account-id"

# Optional: enables meeting join links in notifications
# client_id = "your-zoom-client-id"
# client_secret = "your-zoom-client-secret"

[slack]
client_id = "your-slack-client-id"          # or SLACK_CLIENT_ID
client_secret = "your-slack-client-secret"  # or SLACK_CLIENT_SECRET
signing_secret = "your-slack-signing-secret" # or SLACK_SIGNING_SECRET

[admin]
api_key = "your-admin-key"                  # or ZOOMNOTIFIER_ADMIN_KEY

[log]
level = "info"
format = "text"  # "text" for dev, "json" for production log aggregation
```

### Environment Variables

Every setting can come from the environment instead of the file, so a container
deployment needs no config file. Environment variables override the file.

| Config Key | Env Var |
|---|---|
| `server.host` | `ZOOMNOTIFIER_HOST` |
| `server.port` | `ZOOMNOTIFIER_PORT` |
| `server.url` | `ZOOMNOTIFIER_URL` |
| `server.client_ip_header` | `ZOOMNOTIFIER_CLIENT_IP_HEADER` |
| `database.path` | `ZOOMNOTIFIER_DB_PATH` |
| `database.encryption_key` | `ZOOMNOTIFIER_ENCRYPTION_KEY` |
| `zoom.webhook_secret` | `ZOOM_SECRET` |
| `zoom.account_id` | `ZOOM_ACCOUNT_ID` |
| `zoom.client_id` | `ZOOM_CLIENT_ID` |
| `zoom.client_secret` | `ZOOM_CLIENT_SECRET` |
| `slack.client_id` | `SLACK_CLIENT_ID` |
| `slack.client_secret` | `SLACK_CLIENT_SECRET` |
| `slack.signing_secret` | `SLACK_SIGNING_SECRET` |
| `admin.api_key` | `ZOOMNOTIFIER_ADMIN_KEY` |
| `log.level` | `ZOOMNOTIFIER_LOG_LEVEL` |
| `log.format` | `ZOOMNOTIFIER_LOG_FORMAT` |

### Behind a Reverse Proxy

Webhook rate limiting is per client IP. Behind a proxy (Cloudflare, Fly.io, nginx)
every request arrives from the proxy's address, so all clients share one bucket.
Set `server.client_ip_header` to the header your proxy uses for the real client IP:

- Cloudflare: `CF-Connecting-IP`
- Fly.io without Cloudflare: `Fly-Client-IP`

Only name a header your proxy sets itself: anyone who can reach the app directly
can send that header with any value. The header also sets the address shown in
request logs. Missing or malformed values fall back to the TCP peer address.

### Secrets at Rest

With `database.encryption_key` set, the following columns are encrypted with AES-256-GCM before being written to SQLite: Slack bot tokens, tenant API keys, Zoom client secrets, and IRC passwords. Everything else (workspace names, channel IDs, filters, meeting state) is stored as-is.

- The setup wizard generates a key automatically. For a manual config, run `openssl rand -hex 32`.
- Adding a key to an existing deployment is safe: on the next start, any plaintext secrets are encrypted in place.
- Without a key the service still runs but logs a warning at startup and stores secrets in plaintext.
- **Losing the key loses the secrets.** The service will refuse to read them (and fail loudly) rather than pass garbage to Slack or Zoom. Recovery means every workspace reinstalls the Slack app and re-enters Zoom/IRC credentials. Back up the key separately from the database.
- Key rotation is not automated yet. To rotate: stop the service, decrypt with the old key and re-encrypt with the new one, then start with the new key.

### Run

```bash
./zoom-notifier --config config.toml
```

### Flags

- `--version` -- Show version information
- `--config <path>` -- Path to TOML config file
- `--migrate` -- Run database migrations and exit
- `--setup-listen <host:port>` -- Listen address for setup wizard (default: `localhost:8888`)

## Zoom App Setup

Create a **Server-to-Server OAuth** app in the Zoom Marketplace. This single app handles both webhook events and API access:

1. Go to [Zoom App Marketplace - Build App](https://marketplace.zoom.us/user/build) and sign in
2. Choose **Server-to-Server OAuth**, give it a name (e.g. "zoom-notifier")
3. Copy **Account ID**, **Client ID**, and **Client Secret** from the App Credentials tab
4. Fill in the required fields on the Information tab
5. On the Feature tab, enable **Event Subscriptions** and add:
   - Event notification endpoint: `https://your-server/webhook/zoom`
   - Events: Start Meeting, End Meeting, Participant/Host Joined, Participant/Host Left
6. Copy the **Secret Token** from the Feature tab (this is the webhook secret, not the Client Secret)
7. On the Scopes tab, add `meeting:read:admin`
8. Activate the app

## Slack App Setup

The setup wizard provides a "Create Slack App from Manifest" button that pre-fills all settings. If setting up manually:

1. Create a Slack app at https://api.slack.com/apps
2. Add the `/zoom-notifier` slash command with request URL `https://your-server/slack/commands`
3. Enable Interactivity with request URL `https://your-server/slack/interactions`
4. Set OAuth scopes: `commands`, `chat:write`, `chat:write.public`, `channels:read`, `groups:read`, `im:write`, `im:read`
5. Set the OAuth redirect URL to `https://your-server/slack/callback`
6. Install the app via `https://your-server/slack/install`

The person who installs the app is automatically added as the first admin.

### Slash Commands

**Everyone:**

| Command | Description |
|---|---|
| `/zoom-notifier status` | Show active meetings with participants |
| `/zoom-notifier whois <search>` | List participants by topic (partial match) |
| `/zoom-notifier filters` | List active meeting filters |
| `/zoom-notifier settings` | Show notification settings, filter overrides, and subscriptions (admin) |
| `/zoom-notifier help` | Show available commands (admin commands shown to admins only) |

**Admin only:**

| Command | Description |
|---|---|
| `/zoom-notifier subscribe` | Subscribe a channel (opens channel picker modal) |
| `/zoom-notifier unsubscribe` | Unsubscribe a channel (opens dropdown modal) |
| `/zoom-notifier filter` | Add a meeting topic filter (opens modal) |
| `/zoom-notifier set-suffix <text>` | Set default message suffix |
| `/zoom-notifier set-suffix "Filter" "text"` | Set suffix override on a filter |
| `/zoom-notifier set-link on\|off` | Toggle default meeting links |
| `/zoom-notifier set-link "Filter" on\|off` | Toggle links on a filter |
| `/zoom-notifier admins list` | List admins |
| `/zoom-notifier admins add` | Add an admin (opens user picker modal) |
| `/zoom-notifier admins remove @user` | Remove an admin |
| `/zoom-notifier api-key` | Show tenant API key |
| `/zoom-notifier setup` | Open per-tenant Zoom credential setup page |

Commands with modals also accept text arguments as a fallback (e.g. `/zoom-notifier subscribe #channel`).

Short aliases: `sub`, `unsub`, `subs`, `admin`/`admins`.

## Zoom Account Setup

Zoom accounts are records of their own: each holds the account's webhook
secret and (optionally) its Server-to-Server OAuth credentials for meeting
links. Tenants link to an account; meeting state belongs to the account, so
every tenant linked to it sees the same `status` and `whois`, and each gets
its notifications.

### Self-service (one workspace, its own Zoom account)

1. An admin runs `/zoom-notifier setup` in Slack
2. This returns a private link to a web-based setup form
3. The form collects: Zoom Account ID (required), Client ID and Client Secret (optional, for meeting links)
4. Save -- the workspace is now connected to its Zoom account

Self-service is refused for accounts the operator manages: accounts linked to
another tenant, or with their own webhook secret.

### Operator-managed (shared or additional Zoom accounts)

With the admin API key:

```bash
# Create the account. webhook_secret is the Secret Token of that Zoom app;
# without one, the global zoom.webhook_secret is used.
curl -X PUT "$URL/api/v1/zoom-accounts/$ZOOM_ACCOUNT_ID" -H "Authorization: Bearer $ADMIN_KEY" \
  -H 'Content-Type: application/json' \
  -d '{"webhook_secret":"...","client_id":"...","client_secret":"..."}'

# Link each tenant (Slack workspace or IRC-only tenant) to it
curl -X PUT "$URL/api/v1/tenants/$TENANT_ID/zoom-account" -H "Authorization: Bearer $ADMIN_KEY" \
  -H 'Content-Type: application/json' -d "{\"zoom_account_id\":\"$ZOOM_ACCOUNT_ID\"}"
```

Then point the Zoom app's event subscription at `https://<server>/webhook/zoom`.
All Zoom apps share that one URL: events are verified with their account's
secret, and URL validation is answered with whichever configured secret signed it.

Workspaces linked this way don't need `/zoom-notifier setup`: the command, the
setup page, and the install page (on re-install) all report "Zoom is already
connected" with the account ID and point to `/zoom-notifier subscribe`. The
install page for a brand-new workspace still offers `setup`, noting it can be
skipped when the operator links a shared account.

## Notification Settings

Notifications use a two-tier configuration model:

- **Tenant defaults**: Message suffix and meeting link toggle apply to all notifications
- **Filter overrides**: Individual filters can override the suffix and/or link setting

Example: Tenant default suffix is "the Zoom meeting", but a filter for "Standup" has a suffix override of "the daily standup". Meetings matching "Standup" get the override; everything else gets the default.

With meeting links on, Slack shows the suffix as a clickable link. IRC has no link
markup, so IRC gets the suffix followed by the plain URL, e.g.
`Alice has joined the zoom meeting. https://zoom.us/j/123`.

A tenant can send to several outputs at once: a Slack tenant can also have an IRC
config and IRC subscriptions, and each matching event goes to all of them.

## IRC Setup

Configure IRC via the REST API:

```bash
curl -X PUT https://your-server/api/v1/tenants/$TENANT_ID/irc \
  -H "Authorization: Bearer $TENANT_KEY" \
  -H "Content-Type: application/json" \
  -d '{"server": "irc.libera.chat:6697", "nick": "zoombot", "password": "secret", "use_tls": true}'
```

- `password` is sent as the IRC server password (`PASS`). SASL and NickServ are not supported.
- With `use_tls`, the certificate is verified against the host in `server`, so use a hostname
  the certificate covers, not a bare IP. `insecure_tls: true` skips verification (self-signed certs).
- By default each notification opens a short-lived connection (connect, join, post, quit). A send
  that can't join within 10 seconds fails and is logged as an IRC notification error.
- `"persistent": true` keeps one long-lived connection per tenant and server instead. The bot stays
  joined to every channel it has posted to, reconnects and rejoins automatically if dropped, and
  spaces messages 500 ms apart. Use it for busy channels where a join/quit per message is noisy.
  Changing the config replaces the connection. The connection closes on shutdown.

Then add an IRC subscription:

```bash
curl -X POST https://your-server/api/v1/tenants/$TENANT_ID/subscriptions \
  -H "Authorization: Bearer $TENANT_KEY" \
  -H "Content-Type: application/json" \
  -d '{"type": "irc", "target": "#mychannel"}'
```

## API Documentation

Interactive Swagger UI docs are available at `/api/docs` when the server is running.

The REST API is defined in `api/openapi.yaml` (OpenAPI 3.0). Key endpoints:

- `GET /healthz` -- Health check (version, uptime, database status, tenant count)
- `GET /livez` -- Liveness probe (always 200)
- `GET /readyz` -- Readiness probe (200 if database connected, 503 otherwise)
- `GET /metrics` -- Prometheus metrics
- `POST /webhook/zoom` -- Zoom webhook receiver
- `GET/POST /api/v1/tenants` -- Tenant management (admin key)
- `PUT /api/v1/tenants/{id}/defaults` -- Update tenant notification defaults
- `GET/POST/DELETE /api/v1/tenants/{id}/subscriptions` -- Subscription CRUD
- `GET/POST/PATCH/DELETE /api/v1/tenants/{id}/filters` -- Meeting filter management
- `GET/PUT /api/v1/tenants/{id}/irc` -- IRC configuration
- `PUT /api/v1/tenants/{id}/zoom` -- Zoom API credentials

## Web Pages

| Path | Description |
|---|---|
| `/` | Landing page with links |
| `/setup` | First-run setup wizard (only when unconfigured) |
| `/slack/install` | Slack OAuth install flow |
| `/tenant/setup?key=...` | Tenant self-service Zoom account setup |
| `/api/docs` | Swagger UI API documentation |
| `/privacy` | Privacy policy (plain English) |
| `/terms` | Terms of service (plain English) |
| `/healthz` | Health check endpoint |
| `/livez` | Liveness probe |
| `/readyz` | Readiness probe |
| `/metrics` | Prometheus metrics |

## Deploying

### Fly.io (production)

The repo includes a `Dockerfile` (app plus [Litestream](https://litestream.io)
replication to Tigris), `fly.toml`, and a GitHub Actions deploy workflow. See
[docs/fly.md](docs/fly.md) for setup, migrating an existing database, the
Cloudflare certificate, backups, and rollback.

### systemd

See `contrib/zoom-notifier.service` for a sample systemd unit file.

## License

MIT
