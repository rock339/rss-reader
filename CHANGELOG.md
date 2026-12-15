# CHANGELOG

本文件记录项目的显著变更。格式参考 [Keep a Changelog](https://keepachangelog.com/zh-CN/1.1.0/)，版本号遵循 [Semantic Versioning](https://semver.org/lang/zh-CN/)。

## [Unreleased]

### Fixed

- 文件夹与订阅的 `If-Match` 版本校验改为同一写事务内的原子比较更新，陈旧/并发写入返回 `409 version_conflict`，不再静默覆盖。
- 订阅 `retention_days` / `max_articles` 与用户 `quota_bytes` 正式生效：按用户隐藏并发送删除同步事件，收藏与其他订阅者的可见文章保留，最后一个可见者消失后才回收全局正文；数据库迁移至 v9。
- 后台抓取、全文、全部已读、OPML 刷新和 WebSub 任务纳入统一生命周期；关闭时取消并等待，长轮询立即唤醒，避免退出时数据库先关闭。
- Feed 与图片抓取在拨号阶段再次校验目标 IP，关闭 DNS rebinding 绕过 SSRF 防护的窗口。
- 图片代理改为 `private` 缓存，并对同一资源的并发下载做单飞，避免重复下载与共享缓存串号。
- `/articles/batch` 改为批量查询正文与媒体，`mark-all-read` 改为单条集合 upsert，`websub_subscriptions(topic_url)` 补索引。
- `limit` / 游标解析改为严格整数解析，`If-None-Match` 支持弱校验与逗号列表。

### Added

**账户全生命周期**

- 首次启动引导：无用户时 `GET /meta` 返回 `needs_setup`，`POST /api/v1/setup` 创建首个管理员并自动登录；不再内置默认密码（`RSS_ADMIN_PASSWORD` 仍可预置）。
- 自助注册（默认关闭，管理员在设置中开启）、登出、改密（保留当前会话/令牌，吊销其余）、会话列表与吊销、设备令牌列表与吊销。
- 自助停用与软删除账户（需密码确认）；停用/删除立即吊销全部会话与设备令牌。
- 最后一个启用管理员保护：禁止自我停用/删除，也禁止管理接口把最后管理员降级或停用。
- 密码找回：管理员签发一次性令牌、用户凭邮箱自助申请；令牌哈希入库、30 分钟过期、单次使用、重新签发即作废旧令牌；默认 Mailer 写日志、可替换。

**管理后台**

- 用户管理：分页/搜索/状态过滤、创建、改角色、启停、软删除、签发一次性重置令牌。
- 系统设置：站点名称、是否开放自助注册；`/meta` 对外暴露站点名与注册开关。
- 操作审计（`audit_log`）与登录审计（`auth_audit`）分页接口；管理操作与账户操作均落审计。
- Web 管理后台三页（用户/设置/审计）、账户页、忘记密码页与 `?token=` 重置页，沿用 `--ds-*` 设计变量。

**API 与运维**

- 新增账户与管理端点，统一 `limit` + `cursor` + `next_cursor` 分页；错误码补充 `invalid_password`、`registration_disabled`、`last_admin_protected`、`self_action_forbidden`、`setup_required`、`setup_already_completed`。
- 新增 [docs/API.md](docs/API.md) 完整 API 参考。
- 一键启动脚本 `scripts/quickstart.sh` 与 `make quickstart`；compose 去掉强制密码与密钥，默认走首次启动向导。
- 数据库迁移 v5：`settings`、`audit_log`、`sessions.last_seen_at`。
- 维护任务新增凭据清理：过期/已吊销会话与令牌、180 天前操作审计。

**测试**

- 后端新增账户/会话/管理/权限边界 httptest；Web 新增首次引导、注册、账户、管理后台、密码找回流程测试。
- 移动端新增账户兼容回归：401 清凭据、403 权限拒绝、重置令牌 410/409 映射（Android JVM + iOS XCTest）。
- lint 基线清零：32 个 errcheck 与 3 个 staticcheck 全部修复（不再依赖 nolint 或关闭规则），并对只读游标/已消费响应体的 Close 错误写明显式忽略理由。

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
