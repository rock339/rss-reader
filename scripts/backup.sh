#!/usr/bin/env bash
set -euo pipefail
DB="${RSS_DB:-./data/rss.db}"
DATA="${RSS_DATA_DIR:-./data}"
OUT="${1:-./backups}"

command -v sqlite3 >/dev/null || { echo "sqlite3 is required" >&2; exit 1; }
[ -f "$DB" ] || { echo "database not found: $DB" >&2; exit 1; }
mkdir -p "$OUT"
ts="$(date -u +%Y%m%dT%H%M%SZ)"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT

# VACUUM INTO is safe while the service is running and produces a consistent DB.
sqlite3 "$DB" "VACUUM INTO '$tmp/rss.db'"
if [ -d "$DATA/assets" ]; then
  mkdir -p "$tmp/assets"
  cp -a "$DATA/assets/." "$tmp/assets/"
fi

archive="$OUT/rss-$ts.tar.gz"
tar -C "$tmp" -czf "$archive" .
sha256sum "$archive" > "$archive.sha256"
echo "backup: $archive"
echo "checksum: $archive.sha256"
echo "note: secret.key, env files and TLS certificates are not included"
