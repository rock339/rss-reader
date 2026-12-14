# Phase 0 单用户纵切：任务拆分与验收

> 目标：用最小但完整的纵向切片验证 `/api/v1` 契约、游标同步、订阅/条目模型、抓取调度和 Vue3 Web。  
> 状态：已实现并通过本文件中的验收用例（性能门槛需 `RUN_PERF=1`）。
> Phase 1 的 outbox、清理、bootstrap 分页、多用户隔离见 [PHASE1.md](PHASE1.md)。

## 1. 范围

**做**：

- 单用户管理员种子账号；会话 cookie + 设备 Bearer token。
- 文件夹 CRUD、订阅 CRUD、OPML 导入导出。
- RSS/Atom/JSON Feed 抓取；条件请求、TTL、并发、退避、410 静音。
- GUID 策略/兜底/降级；内容哈希与内容版本。
- 文章列表/详情/搜索/游标分页/ETag。
- 已读/收藏、批量状态、mark-all-read 任务、幂等。
- 同步 bootstrap/changes/status、长轮询、墓碑、游标边界。
- 图片懒代理与离线可取得资源。
- Vue3 最小 Web；本地只读缓存。
- 单元测试、性能门槛、lint、文档。

**不做（Phase 1+）**：

- 多用户管理 UI/配额/审计；团队共享订阅。
- 离线 outbox、图片预取配额、冲突 UI。
- 全文提取、WebSub、搜索索引、GReader 适配、Android/iOS。
- 变更表自动清理、PostgreSQL 多实例。

## 2. 任务拆分（可独立验收）

| ID | 任务 | 主要文件 | 依赖 | 验收 |
|---|---|---|---|---|
| P0-01 | 项目骨架、配置、SQLite schema、迁移 | `cmd/rssd`、`internal/store` | — | A01 |
| P0-02 | 用户、bcrypt、session、API token、撤销 | `internal/store/store.go`、`server.go` | P0-01 | A02 |
| P0-03 | 文件夹 CRUD、删除移动到未分类、同步事件 | `store/subscriptions.go`、`handlers.go` | P0-02 | A03 |
| P0-04 | 订阅 CRUD、URL 规范化、OPML 导入/导出 | `store/subscriptions.go`、`server/opml.go` | P0-03 | A04 |
| P0-05 | HTTP 抓取、SSRF、条件请求、超时/大小限制 | `feed/feed.go` | P0-01 | A05 |
| P0-06 | RSS/Atom/JSON 解析、HTML 清洗、GUID/内容哈希 | `feed/feed.go`、`store/articles.go` | P0-05 | A06、A07 |
| P0-07 | 调度器、4 路并发、TTL、退避、失败计数 | `server/fetch.go` | P0-04/05/06 | A05、A15 |
| P0-08 | 文章列表/详情、过滤、游标、ETag | `store/articles.go`、`handlers.go` | P0-06 | A08、A09 |
| P0-09 | 已读/收藏、批量、幂等、mark-all-read 任务 | `store/articles.go`、`store/jobs.go`、`handlers.go` | P0-08 | A10 |
| P0-10 | 同步序列、bootstrap/changes/status、长轮询、墓碑 | `store/sync.go`、`server/notifier.go` | P0-03/09 | A11、A12 |
| P0-11 | 图片重写、懒代理、ETag、路径防护 | `store/articles.go`、`server/assets.go` | P0-06 | A13 |
| P0-12 | 任务表、刷新任务、任务查询 | `store/jobs.go`、`handlers.go` | P0-02 | A10 |
| P0-13 | Vue3 最小 Web：登录/订阅/列表/正文/状态 | `web/src` | P0-02…10 | A14 |
| P0-14 | 测试、基准、lint、性能与文档 | `*_test.go`、`docs/` | 全部 | A15…A18 |

依赖图：

```text
P0-01 -> P0-02 -> P0-03 -> P0-04
   |        |        |
   +-> P0-05 -> P0-06 -> P0-07
                    |
                    +-> P0-08 -> P0-09 -> P0-10
                    |                     |
                    +-> P0-11            +-> P0-12
                                   P0-13 <- all
                                   P0-14 <- all
```

## 3. 验收用例

### A01 schema 与启动

```sh
rm -f /tmp/rss.db
sqlite3 /tmp/rss.db < ../spec/db/schema.sqlite.sql
sqlite3 /tmp/rss.db "PRAGMA foreign_key_check;"
```

期望：无输出（外键一致）；`schema_migrations` 有版本 4（Phase 3 迁移，含 auth_audit）。

### A02 认证

- 错误密码 -> `401 unauthorized`。
- 正确密码 -> `200` + `Set-Cookie`。
- `POST /auth/tokens` -> 201，token 可用。
- 无 token 访问 `/articles` -> 401。
- 撤销 token 后 -> 401。

### A03 文件夹

- 创建重名 -> 409。
- 删除文件夹 -> 204；订阅 `folder_id=null`。
- `sync/changes` 包含 `folder.delete` 与 `subscription.upsert`。

### A04 订阅与 OPML

- 重复订阅 -> 409。
- 退订后重新订阅成功（软删 + 部分唯一索引）。
- OPML 导入 1 条 -> `imported=1`；导出包含 `xmlUrl`。
- 手动刷新 -> 202 Job；`GET /jobs/{id}` 最终 `done`。

### A05 抓取与条件请求

- 200 Feed 解析并入库。
- 第二次带 ETag -> 304，ETag 不被清空。
- 私有/回环 URL 在 `AllowPrivate=false` 时被拒绝。
- 429/503 按 `Retry-After`；连续失败退避增长，cap 24h。

### A06 解析与清洗

- RSS/Atom/JSON Feed 均能解析。
- `<script>`、`onerror`、`iframe` 被清洗。
- 图片保留并重写。

### A07 去重与 GUID

- 同 GUID 重复抓取不新增。
- 内容变化 -> `content_version+1`。
- GUID 重复/空 -> 降级并最终唯一。
- 连续抓 10 次文章数不变。

### A08 列表与分页

- `GET /articles?limit=2` 连续翻页，5 篇无重复、无遗漏。
- `state=unread/starred` 过滤正确。
- `ids` 最多 50 个；过滤正确。
- 10 万篇 p95 ≤ 200 ms（A15）。

### A09 详情与 ETag

- `GET /articles/{id}` 返回清洗 HTML。
- 带 `If-None-Match` -> 304。
- 不存在/不可见 -> 404。

### A10 状态、批量、幂等

- 首次标已读 -> `version=1`，`seq>0`。
- 同 `mutation_id`/Idempotency-Key 重放 -> 同一响应 + `Idempotency-Replayed: true`。
- 同 key 不同 body -> 409 `idempotency_key_reused`。
- 批量 200 条内逐项结果；部分失败仍 200。
- `mark-all-read` -> 202 Job；bulk 变更可同步。

### A11 同步

- `bootstrap` 返回 folders/subscriptions/articles + `seq`。
- `changes?since_seq=seq` 空流。
- 新订阅/文章/状态 -> changes 顺序正确。
- `since_seq > current` -> 409 `cursor_ahead`。
- `since_seq` 超出保留窗口 -> 410 `sync_reset_required`。

### A12 长轮询

- `wait=25` 无变更 -> 挂起，超时返回空 200。
- 期间创建文件夹 -> 100 ms 级唤醒并返回 `folder` 变更。
- 每用户并发超限 -> 429 `too_many_waiters`（最多 2 个）。

### A13 图片代理

- 文章 HTML 只引用 `/api/v1/assets/{id}`。
- 首次 GET 下载并落盘；返回正确 Content-Type/ETag。
- 二次带 ETag -> 304。
- 非图片/超 10 MiB/路径逃逸 -> 拒绝。

### A14 Web E2E

浏览器：登录 -> 订阅 `http://127.0.0.1:18092/feed.xml` -> 看到 “First post” -> 打开显示 “Hello world” -> 无错误 toast。  
已用浏览器自动化验证 PASS。

### A15 性能门槛

```sh
RUN_PERF=1 go test ./internal/server -run 'TestFetchThroughput100|TestAPILatency100k' -v
RUN_PERF=1 go test ./internal/store -run TestMemoryCeiling100k -v
```

期望：

- API p95 ≤ 200 ms（实测 85.4 ms）。
- RSS ≤ 256 MiB（实测 28 MiB）。
- 抓取 ≥ 50 篇/秒（实测 2793 篇/秒）。
- 10 万篇 heap 不超 256 MiB（实测 heap_alloc 0 MiB / heap_sys 7 MiB）。

### A16 静态检查

```sh
golangci-lint run --timeout 3m
go vet ./...
```

期望：0 issue。  
`go test -race` 在本环境因缺少 gcc 无法执行；CI 需补 `CGO_ENABLED=1`。

### A17 错误模型

- 所有错误 `application/problem+json`，含 `code`、`status`、`request_id`。
- 401/403/404/409/410/422/429/500 至少各有一条测试或手工验证。

### A18 安全

- SSRF：回环/私有/`file://` 拒绝。
- XSS：脚本/事件属性/iframe 清洗。
- 路径：`/assets` 不能读数据目录外文件。
- 默认密码启动 WARN。

## 4. Definition of Done

- [x] A01–A14、A16–A18 通过。
- [x] A15 性能门槛通过（`RUN_PERF=1`）。
- [x] `golangci-lint` 0 issue；`go vet` 0 issue。
- [x] OpenAPI/DDL 与实现一致（Phase 0 已实现路径）。
- [x] README、性能记录、Bug 记录、本计划齐全。
- [x] 未提交、未推送；未修改无关文件。

## 5. 与规格的差异（Phase 0 实现取舍）

| 规格 | Phase 0 实现 | 原因 |
|---|---|---|
| bootstrap 分页 | 单页最多 500 篇 | 单用户纵切先验证契约；Phase 1 补快照分页 |
| 变更保留清理 | 未实现 | Phase 1；当前 `oldest_retained_seq` 恒为 1 |
| 离线 outbox | 未实现；Web 只读缓存 | Phase 1；规格已给出状态机 |
| 媒体内容寻址 | URL 占位 hash + 懒下载落盘 | Phase 0 先保证离线可取；Phase 1 字节级去重 |
| 全文/WebSub/GReader | 501/未实现 | Phase 2/3 |
| Postgres | SQLite 主库 | 报告已定；多实例时切换 |

这些差异不改变 API 的路径与语义，Phase 1 可在不破坏契约的前提下补齐。
