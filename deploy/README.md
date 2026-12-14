# 部署

## Docker Compose

1. 启动（首次启动进入 `/setup` 向导创建管理员）：

```sh
docker compose up -d --build
docker compose ps
curl -fsS http://127.0.0.1:8080/api/v1/meta   # needs_setup: true
```

可选：用环境变量预置管理员并跳过向导：

```sh
export RSS_ADMIN_EMAIL='owner@example.com'
export RSS_ADMIN_PASSWORD='至少8位'
docker compose up -d --build
```

可选：启用 WebSub（需要外部可达的 HTTPS 地址与 32 字节密钥）：

```sh
export RSS_BASE_URL='https://rss.example.com'
export RSS_SECRET_KEY="$(openssl rand -base64 32)"
docker compose up -d --build
```

数据在命名卷 `rss-data` 的 `/data`。容器以 UID/GID 10001 非 root 运行，根文件系统只读，`/tmp` 为 tmpfs，丢弃全部 capability。WebSub 关闭时不需要任何密钥文件。

## systemd

1. 安装二进制与用户：

```sh
sudo install -m 0755 bin/rssd /usr/local/bin/rssd
sudo useradd --system --home /var/lib/rss-reader --shell /usr/sbin/nologin rssreader
sudo install -d -m 0700 -o rssreader -g rssreader /var/lib/rss-reader
sudo install -d -m 0750 -o root -g rssreader /etc/rss-reader
```

2. 配置：

```sh
sudo cp deploy/rss-reader.env.example /etc/rss-reader/rss-reader.env
sudo chmod 600 /etc/rss-reader/rss-reader.env
sudo editor /etc/rss-reader/rss-reader.env
# 可选：启用 WebSub 时生成密钥
sudo openssl rand -base64 32 | sudo tee /etc/rss-reader/secret.key >/dev/null
sudo chown rssreader:rssreader /etc/rss-reader/secret.key
sudo chmod 600 /etc/rss-reader/secret.key
```

首次启动后打开 `http://<host>:8080/setup` 创建管理员；也可在 env 文件里设置 `RSS_ADMIN_EMAIL` / `RSS_ADMIN_PASSWORD` 预置。

3. 安装 unit：

```sh
sudo cp deploy/rss-reader.service /etc/systemd/system/rss-reader.service
sudo systemctl daemon-reload
sudo systemctl enable --now rss-reader
systemctl status rss-reader --no-pager
journalctl -u rss-reader -f
```

Unit 使用 `StateDirectory=rss-reader`、`ProtectSystem=strict`、`NoNewPrivileges`、`PrivateTmp`，只允许写 `/var/lib/rss-reader`。

## 反向代理

- 必须由反代终止 TLS，并转发到 `127.0.0.1:8080`。
- HSTS 只在 TLS 或 `X-Forwarded-Proto: https` 时发送；反代应设置该头。
- WebSub 的 `RSS_BASE_URL` 必须是对外可访问的 HTTPS 地址，回调路径 `/api/v1/websub/callback`。
- 限流按 `RemoteAddr`；反代需保留真实客户端 IP（当前服务不信任 `X-Forwarded-For`，如需按真实 IP 限流要在可信层处理）。

## 备份与恢复

```sh
# 在线一致性备份（SQLite VACUUM INTO + assets）
RSS_DB=/var/lib/rss-reader/rss.db \
RSS_DATA_DIR=/var/lib/rss-reader \
./scripts/backup.sh /var/backups/rss-reader

# 恢复前先停服务
sudo systemctl stop rss-reader
RSS_DB=/var/lib/rss-reader/rss.db \
RSS_DATA_DIR=/var/lib/rss-reader \
./scripts/restore.sh /var/backups/rss-reader/rss-YYYY....tar.gz --yes
sudo systemctl start rss-reader
```

备份不包含 `secret.key`、systemd env、TLS 证书；请单独备份密钥。

## 构建说明

Dockerfile 需要 `golang:1.26-alpine`、`node:22-alpine`、`alpine:3.22`。当前沙箱没有 Docker，镜像未实际构建；语法与多阶段路径已人工检查。首次构建需要能拉取基础镜像与 npm/Go 依赖。
