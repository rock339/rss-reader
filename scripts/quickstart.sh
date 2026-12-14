#!/usr/bin/env bash
# One-command local start: build web + binary, then run from ./data.
# The first visitor completes the admin setup wizard at /setup.
set -euo pipefail
cd "$(dirname "$0")/.."

if ! command -v go >/dev/null 2>&1; then
  echo "缺少 Go（需要 1.26+）：https://go.dev/dl/" >&2
  exit 1
fi
if ! command -v npm >/dev/null 2>&1; then
  echo "缺少 Node/npm（需要 Node 20+）" >&2
  exit 1
fi

if [ ! -d web/node_modules ]; then
  echo "== 安装 Web 依赖 =="
  (cd web && npm ci)
fi

echo "== 构建 Web 资源与单二进制 =="
make build

mkdir -p data

# WebSub is optional. Only generate a key when a public base URL is configured.
if [ -n "${RSS_BASE_URL:-}" ] && [ -z "${RSS_SECRET_KEY:-}" ] && [ -z "${RSS_SECRET_KEY_FILE:-}" ]; then
  if command -v openssl >/dev/null 2>&1; then
    mkdir -p deploy
    if [ ! -f deploy/secret.key ]; then
      openssl rand -base64 32 > deploy/secret.key
      chmod 600 deploy/secret.key
      echo "已生成 WebSub 密钥：deploy/secret.key"
    fi
    export RSS_SECRET_KEY_FILE="$PWD/deploy/secret.key"
  fi
fi

ADDR="${RSS_ADDR:-:8080}"
echo "== 启动 rssd（${ADDR}）=="
if [ -z "${RSS_ADMIN_PASSWORD:-}" ]; then
  echo "首次启动：打开 http://127.0.0.1:8080/setup 创建管理员"
  echo "（也可用 RSS_ADMIN_EMAIL / RSS_ADMIN_PASSWORD 预置管理员）"
fi

exec ./bin/rssd
