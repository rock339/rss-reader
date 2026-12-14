# 交付清单（Phase 4 收口）

## 1. 已实现

### 功能

- 订阅/文件夹/OPML；RSS/Atom/JSON Feed；GUID 去重与降级。
- 增量同步、bootstrap 分页、墓碑、长轮询、离线 outbox。
- 全文 readability 抽取、图片代理、失败回退原文。
- WebSub 订阅/challenge/HMAC push/lease 续期；secret AES-256-GCM。
- FTS5（trigram）标题/正文搜索、索引更新/optimize。
- 多用户隔离（文章/assets/jobs/订阅）。
- GReader 最小子集（ClientLogin/token/订阅/未读/edit-tag）。
- Web UI（Vue3 + 手写 CSS，`--ds-*`）。

### 安全

- bcrypt 密码；session/API token 只存 SHA-256。
- Cookie HttpOnly/SameSite=Strict；写请求 Origin 校验。
- SSRF 防护（逐跳重定向校验）；HTML 白名单清洗；资源路径逃逸防护。
- CSP、HSTS（TLS/反代 https）、X-Content-Type-Options、Referrer-Policy、Permissions-Policy、COOP/CORP、X-Frame-Options。
- API/登录令牌桶限流；登录成功/失败审计（IP 哈希）。
- WebSub secret AES-GCM；密钥启动校验。

### 部署/运维

- `Dockerfile`、`docker-compose.yml`、`.dockerignore`。
- `deploy/rss-reader.service`、`deploy/rss-reader.env.example`、`deploy/README.md`。
- `scripts/backup.sh`、`scripts/restore.sh`。
- `cmd/rss-import` FreshRSS SQLite 迁移；OPML API。

## 2. 已验证

| 项 | 证据 |
|---|---|
| Go 单测 | `go test ./...` 通过 |
| 静态检查 | `go vet ./...`、`golangci-lint` 0 issue |
| 10 万篇列表 | p95 85.4 ms（p50 70.1 ms） |
| 10 万篇 FTS | p95 0.67 ms（p50 0.60 ms） |
| 进程 RSS | 28 MiB |
| 抓取吞吐 | 2793 篇/秒（100 篇） |
| Readability | 0.68 ms/op，272 KB/op |
| 全文成功/失败回退 | `TestFulltextJob` / `TestFulltextFailureKeepsFeedBody` |
| WebSub | `TestWebSubSubscribeVerifyAndPush`（含重复/续期） |
| 离线 outbox | Node 8/8 + headless Chrome 断网 2 条操作收敛 |
| GReader | `TestGReaderMinimalSubset` |
| 安全响应头 | `TestSecurityHeaders` |
| 限流/审计 | `TestRateLimitReturns429`、`TestLoginFailureAudit` |
| 密钥 | `TestSecretBoxRoundTripAndTamper`、`TestLoadSecretKey` |
| 备份/恢复 | 本机 temp DB + assets：`backup.sh` -> `restore.sh --yes`，数据与图片一致 |
| FreshRSS 迁移 | `TestFreshRSSImportFoldersFeedsAndState`（Fake DB + mock feed） |
| systemd unit | `systemd-analyze verify` 语法通过（仅提示二进制未安装） |
| CSS 规范 | 无 `backdrop-filter`/渐变/3D；组件间距/颜色走 `--ds-*` |

## 3. 未验证（及原因）

| 项 | 原因 |
|---|---|
| Docker 镜像实际构建/运行 | 当前沙箱没有 `docker`/`docker compose`；仅完成多阶段路径与文件审查 |
| systemd 实际启动 | 当前环境非 systemd 主机，无法 `systemctl start`；unit 仅语法校验 |
| 真实 FreshRSS 实例迁移 | 只有 Fake SQLite fixture；FreshRSS 版本/表结构/编码差异未实测 |
| 真实 TLS/HSTS 反代 | 无公网域名/证书/反代；用 `X-Forwarded-Proto` 单测 HSTS |
| 真实 WebSub hub 互通 | 用 mock hub 验证协议；未对接 Google/Feedly 等真实 hub |
| iOS/Android 构建 | 环境无 Xcode/Android SDK（见 IOS-ENV.md / ANDROID-ENV.md） |
| `go test -race` | 环境缺 gcc/CGO |
| Docker 命名卷非 root 写权限 | 依赖 Docker 初始化 volume 时复制 `/data` 权限；需实际镜像验证 |
| 大账号 bootstrap 性能 | 当前 100k 列表/FTS 门槛通过；bootstrap 本身未单独压测 |

## 4. 产物路径

- 部署：[Dockerfile](../Dockerfile)、[docker-compose.yml](../docker-compose.yml)、[deploy/README.md](../deploy/README.md)
- 备份：[backup.sh](../scripts/backup.sh)、[restore.sh](../scripts/restore.sh)
- 迁移：[MIGRATION.md](MIGRATION.md)、[cmd/rss-import](../cmd/rss-import/main.go)
- 安全：[PHASE3.md](PHASE3.md)、[BUGS.md](BUGS.md)
- 性能：[PERFORMANCE.md](PERFORMANCE.md)
- 移动端评估：[IOS-ENV.md](IOS-ENV.md)、[ANDROID-ENV.md](ANDROID-ENV.md)

## 5. 复现命令

```sh
./scripts/test.sh
./scripts/perf.sh
cd web && npm test

# 备份/恢复
RSS_DB=./data/rss.db RSS_DATA_DIR=./data ./scripts/backup.sh ./backups
RSS_RESTORE_FORCE_RUNNING=0 RSS_DB=./data/rss.db RSS_DATA_DIR=./data ./scripts/restore.sh ./backups/rss-....tar.gz --yes

# FreshRSS
go run ./cmd/rss-import -db ./data/rss.db -data ./data -email admin@example.com \
  -freshrss /path/to/freshrss/data/users/<user>/db.sqlite -fetch=true
```

## 6. 剩余风险

- 限流是单进程内存桶；多实例需网关/Redis。
- GReader 仅最小子集，UUID ID；不支持 `stream/contents`。
- WebSub 单 hub、无持久重试队列；密钥轮换需重新订阅。
- FreshRSS GUID 策略不一致时已读无法迁移（`unmatched`）。
- Docker/systemd/真实 hub/真实 FreshRSS 需要目标环境验收。
EOF