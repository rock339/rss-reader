# CHANGELOG

本文件记录项目的显著变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

## [Unreleased]

暂无。

## [0.1.0] - 2026-12-15

首个可运行的纵向切片版本：单用户（含多用户隔离校验）的 Go 服务端 + Vue3 Web，覆盖订阅、抓取、阅读、离线同步、全文、搜索与 WebSub。移动端未实现。

### Added

**服务端与数据层**

- Go 单二进制 `rssd`；SQLite（`modernc.org/sqlite`，无 CGO）；`/api/v1` 契约。
- 文件夹与订阅 CRUD；删除文件夹时订阅移入未分类并产生同步事件；OPML 导入/导出。
- RSS 2.0 / Atom / JSON Feed 解析；HTML 白名单清洗（`bluemonday`）；相对 URL 图片重写。
- 抓取调度：到期源、4 路并发、条件请求、TTL、指数退避、失败计数、410 静音。
- GUID 策略与兜底降级、源内唯一去重、内容哈希与内容版本。
- 文章列表（文件夹/订阅/状态/搜索/ids/游标）、详情、ETag 304、批量补水；keyset 分页。
- 已读/收藏、批量状态、`mark-all-read` 异步任务；`mutation_id` 幂等键。
- 增量同步：bootstrap 快照分页（`snapshot_id` + cursor，10 分钟 TTL）、changes、status、长轮询（不持有事务）、墓碑事件、`since_seq` 边界与重置错误。
- `sync_changes` 自动清理与 `oldest_retained_seq` 前移。
- 图片懒代理 `/api/v1/assets/{id}`：首次请求落盘、ETag/304、大小与类型限制、路径逃逸防护。
- 全文抓取：readability 抽取 + 图片重写，失败回退 Feed 原文。
- SQLite FTS5（trigram）标题/正文搜索，索引随写入同步并可 optimize。
- WebSub：订阅、challenge 校验、HMAC 验签、payload 去重、lease 续期、失败回退轮询。
- GReader 最小子集：`ClientLogin`、`token`、`subscription/list`、`unread-count`、`edit-tag`。

**安全**

- bcrypt 密码；session cookie HttpOnly / SameSite=Strict；写请求 Origin 校验。
- 设备 Bearer token 只存 SHA-256，可撤销。
- SSRF 防护：仅 http/https、拒绝私有/回环/链路本地地址、重定向逐跳校验。
- CSP、HSTS（TLS 或 `X-Forwarded-Proto: https`）、Referrer-Policy、Permissions-Policy、COOP/CORP、nosniff。
- API 与登录分别令牌桶限流；登录成功/失败写 `auth_audit`（IP 只存哈希）。
- WebSub secret 以 AES-256-GCM 存库（`RSS_SECRET_KEY` 或密钥文件），启动校验。
- 所有用户态查询带 `user_id`；文章、assets、jobs、订阅做跨用户隔离校验。

**Web 端**

- Vue3 + Vite + 手写 CSS，无第三方 UI 组件库，统一 `--ds-*` 设计变量。
- 登录、订阅与文件夹、文章列表/正文、已读/收藏、全文按钮、服务端搜索、实时与待验证徽标。
- 离线 outbox：断网写操作入库，恢复后按序重放，服务端响应收敛；列表/正文本地缓存。

**部署与运维**

- `Dockerfile`（多阶段，非 root、只读根文件系统）与 `docker-compose.yml`（命名卷、healthcheck、capability 全部丢弃）。
- `deploy/rss-reader.service`、`deploy/rss-reader.env.example`、`deploy/README.md`。
- `scripts/backup.sh` / `scripts/restore.sh`：SQLite `VACUUM INTO` + assets 的一致性备份与恢复。
- `cmd/rss-import`：从 FreshRSS SQLite 迁移文件夹、订阅、已读/收藏（按 GUID 精确匹配）。

**工程与文档**

- 测试：Go 单测（store/feed/server/migrate）、Web outbox Node 测试（8 项）、性能门槛测试。
- `scripts/test.sh`、`scripts/perf.sh`、`scripts/bench.sh`、`Makefile`。
- 阶段文档 `docs/PHASE0.md`–`docs/PHASE3.md`、性能基线、Bug 记录、迁移说明、交付清单、移动端环境评估。
- 本次整理新增标准 README、本 CHANGELOG、`VERSION`、`docs/README.md` 索引与 v0.1.0 Release Notes。

### Changed

- HTML 清洗策略改为包级只读复用，1000 篇解析从 311.3 ms 降至 23.9 ms（约 13×）。
- 抓取入库改为单事务批量 upsert：50 篇从 374 篇/秒提升至 3822 篇/秒（约 10×）。
- 文章列表由 offset 分页改为 keyset 游标分页（10 万篇深页 190.6 ms → 130.8 ms）。
- 长轮询改为「查询 → 注册通知 → 复查 → 等待」，避免长时间持有 SQLite 事务。

### Known limitations

- Docker 镜像未在真实 Docker 环境构建/运行；systemd unit 仅语法校验。
- 真实 FreshRSS 实例迁移未实测（仅有 Fake SQLite fixture）。
- 未对接真实 WebSub hub；单 hub、无持久重试队列、密钥轮换需重新订阅。
- iOS / Android 无原生代码，仅完成环境与共享 API 边界评估。
- `go test -race` 未执行（环境缺 gcc/CGO）。
- golangci-lint v2.16.0 默认规则集存在 35 个未修复问题（errcheck 32、staticcheck 3）。
- 限流为单进程内存桶，多实例部署需前置网关或外部存储。
- 移动端、GReader 全量兼容、媒体内容寻址等未实现。

[Unreleased]: https://github.com/rock339/rss-reader/compare/v0.1.0...HEAD
[0.1.0]: https://github.com/rock339/rss-reader/releases/tag/v0.1.0
