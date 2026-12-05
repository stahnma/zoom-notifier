#!/bin/sh
# Container entrypoint: restore the database from the Tigris replica if the
# volume has none, then run zoom-notifier under Litestream so every write is
# replicated. Litestream forwards SIGINT/SIGTERM to the app and exits with it.
set -eu

db="${ZOOMNOTIFIER_DB_PATH:?ZOOMNOTIFIER_DB_PATH must be set}"
mkdir -p "$(dirname "$db")"

if [ -z "${BUCKET_NAME:-}" ]; then
  echo "entrypoint: BUCKET_NAME not set; running WITHOUT Litestream replication" >&2
  exec /usr/local/bin/zoom-notifier
fi

# No-op when the volume already has a database (the normal case) or when the
# bucket is still empty (first boot before any data exists).
litestream restore -config /etc/litestream.yml -if-db-not-exists -if-replica-exists "$db"

exec litestream replicate -config /etc/litestream.yml -exec /usr/local/bin/zoom-notifier
