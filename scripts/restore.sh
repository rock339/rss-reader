#!/usr/bin/env bash
set -euo pipefail
ARCHIVE="${1:-}"
YES="${2:-}"
DB="${RSS_DB:-./data/rss.db}"
DATA="${RSS_DATA_DIR:-./data}"

[ -n "$ARCHIVE" ] && [ -f "$ARCHIVE" ] || { echo "usage: $0 <backup.tar.gz> --yes" >&2; exit 2; }
[ "$YES" = "--yes" ] || { echo "refusing to restore without --yes; stop the service first" >&2; exit 2; }
command -v sqlite3 >/dev/null || { echo "sqlite3 is required" >&2; exit 1; }
if pgrep -x rssd >/dev/null 2>&1 && [ "${RSS_RESTORE_FORCE_RUNNING:-0}" != "1" ]; then
  echo "rssd is running; stop it before restore" >&2
  exit 1
fi

ts="$(date -u +%Y%m%dT%H%M%SZ)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
tar -xzf "$ARCHIVE" -C "$tmp"
[ -f "$tmp/rss.db" ] || { echo "archive has no rss.db" >&2; exit 1; }
check="$(sqlite3 "$tmp/rss.db" 'PRAGMA integrity_check;')"
[ "$check" = "ok" ] || { echo "integrity_check failed: $check" >&2; exit 1; }

mkdir -p "$(dirname "$DB")" "$DATA"
if [ -f "$DB" ]; then
  mv "$DB" "$DB.bak-$ts"
fi
install -m 0600 "$tmp/rss.db" "$DB"
if [ -d "$tmp/assets" ]; then
  if [ -d "$DATA/assets" ]; then
    mv "$DATA/assets" "$DATA/assets.bak-$ts"
  fi
  cp -a "$tmp/assets" "$DATA/assets"
fi
rm -f "$DB-wal" "$DB-shm"
echo "restored: $DB"
echo "previous DB: $DB.bak-$ts (if it existed)"
echo "start the service, then verify /api/v1/meta and login"
