# v0.1.0 Release Notes

发布日期：2026-12-15
标签：`v0.1.0`（对应 [VERSION](../VERSION)）
变更记录：[CHANGELOG](../CHANGELOG.md)

## 1. 发布范围

v0.1.0 是首个可运行的纵向切片：**Go 服务端 + SQLite + Vue3 Web**，对外统一 `/api/v1`。移动端只有环境评估，没有原生代码。

### 包含

- **订阅与抓取**：文件夹/订阅 CRUD、OPML 导入导出、RSS/Atom/JSON Feed、条件请求、TTL 调度、4 路并发、指数退避、410 静音、GUID 去重与降级。
- **阅读与状态**：文章列表/详情、游标分页、过滤与搜索、已读/收藏、批量状态、`mark-all-read`、`mutation_id` 幂等。
- **同步与离线**：bootstrap 快照分页、changes 长轮询、墓碑、`since_seq` 边界、变更清理；Web 端 outbox 断网写入与恢复重放。
- **全文与媒体**：readability 抽取（失败回退原文）、图片懒代理与本地缓存、ETag 304。
- **搜索**：SQLite FTS5（trigram）标题/正文搜索。
- **WebSub**：challenge、HMAC 验签、去重、lease 续期、失败回退轮询；secret AES-256-GCM。
- **账户与安全**：bcrypt、session cookie、设备 token（只存 SHA-256）、限流、登录审计、SSRF 防护、安全响应头、跨用户隔离。
- **兼容层**：GReader 最小子集（ClientLogin/token/订阅/未读/edit-tag）。
- **Web UI**：登录、订阅、列表/正文、已读收藏、全文、搜索、离线缓存；手写 CSS + `--ds-*`。
- **部署与运维**：Dockerfile/docker-compose、systemd unit、备份/恢复脚本、FreshRSS 迁移 CLI。

### 不包含

- Android / iOS 原生客户端。
- 插件或扩展运行时、Fever API、HTML/XPath 网页抓取订阅。
- GReader 全量兼容（无 `stream/contents`，ID 为 UUID）。
- 多实例部署所需的共享限流/任务队列。
- 媒体内容寻址（当前按 URL 占位 hash + 懒下载落盘）。

## 2. 已验证

| 项 | 命令 / 证据 | 结果 |
|---|---|---|
| Go 单测 | `go test ./...` | 通过（feed、store、server、migrate） |
| 静态检查 | `go vet ./...` | 无输出 |
| Web 测试 | `node --test outbox.test.mjs` | 8/8 |
| Web 构建 | `npm run build` | 成功，产物 `internal/server/dist` |
| 列表延迟 | `RUN_PERF=1 go test ./internal/server -run TestAPILatency100k` | p95 78.7 ms（10 万篇） |
| FTS 搜索延迟 | 同上 | p95 1.20 ms |
| 进程 RSS | 同上 | 28 MiB |
| 抓取吞吐 | `RUN_PERF=1 go test ./internal/server -run TestFetchThroughput100` | 2394 篇/秒（100 篇，httptest） |
| 100k 内存 | `RUN_PERF=1 go test ./internal/store -run TestMemoryCeiling100k` | heap_sys 7 MiB |
| 备份/恢复 | `scripts/backup.sh` → `scripts/restore.sh --yes` | 本机临时库与 assets 一致 |
| systemd unit 语法 | `systemd-analyze verify` | 通过（仅提示二进制未安装） |

更早一次基线（`docs/PERFORMANCE.md`）记录为：列表 p95 85.4 ms、搜索 p95 0.67 ms、抓取 2793 篇/秒、RSS 28 MiB；差异属机器波动，量级一致。

## 3. 未验证项（重要）

以下内容**没有在真实环境验证**，使用前请在目标环境自行确认：

| 项 | 现状 | 原因 |
|---|---|---|
| Docker 镜像构建与运行 | Dockerfile / docker-compose 仅人工审查 | 构建环境无 `docker` / `docker compose` |
| Docker 命名卷非 root 写权限 | 依赖镜像初始化 `/data` 权限，未实测 | 同上 |
| systemd 实际启动 | unit 只做 `systemd-analyze verify` | 环境非 systemd 主机，无法 `systemctl start` |
| 真实 FreshRSS 迁移 | 仅 Fake SQLite fixture + mock feed 的测试 | FreshRSS 版本/表结构/GUID 策略/编码差异未实测 |
| 真实 WebSub hub 互通 | 协议用 mock hub 验证 | 无公网域名/证书，未对接 Google/Feedly 等 hub |
| 真实 TLS/HSTS 反向代理 | 仅用 `X-Forwarded-Proto` 单测 HSTS | 无公网证书与反代 |
| iOS / Android | 仅 `IOS-ENV.md` / `ANDROID-ENV.md` 评估 | 环境无 Xcode / Android SDK，未创建工程 |
| `go test -race` | 未执行 | 环境缺 gcc/CGO |
| golangci-lint 清洁度 | 35 issues（errcheck 32、staticcheck 3） | 整理时未修改代码，未豁免规则 |
| 大账号 bootstrap 性能 | 未单独压测 | 仅验证了 10 万篇列表与搜索门槛 |
| 公网抓取吞吐 / 并发 API | 未做 | httptest 不含 DNS/TLS/RTT；目标单用户纵切 |

## 4. 升级与安装

全新安装见 [README 快速开始](../README.md#快速开始)；部署细节见 [deploy/README.md](../deploy/README.md)。

从 FreshRSS 迁移见 [MIGRATION.md](MIGRATION.md)，注意：

- OPML 不含已读/收藏状态。
- FreshRSS CLI 迁移需 `-fetch=true`，且只按确切 GUID 匹配，未匹配计入 `unmatched`。
- 建议停服务或在维护窗口执行迁移。

## 5. 已知风险

- 限流为单进程内存桶；多实例部署需网关或外部存储。
- WebSub 单 hub、无持久重试队列；密钥轮换后需重新订阅。
- GReader 仅最小子集，第三方客户端兼容未做回归。
- 备份不包含 `secret.key`、env 文件与 TLS 证书，需单独保存密钥。
- 默认管理员密码仅用于本地开发，生产必须通过 `RSS_ADMIN_PASSWORD` 覆盖。

## 6. 反馈

问题请附复现步骤、环境（OS、Go/Node 版本、SQLite 版本）与相关日志；性能问题请附 `./scripts/perf.sh` 输出。
