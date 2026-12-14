# RSS Reader

自托管、离线优先的 RSS 阅读器，功能范围参考 FreshRSS：订阅管理、抓取调度、去重、增量同步、离线缓存、全文抓取与图片代理、WebSub、全文搜索、多用户隔离。

服务端为 Go 单二进制 + SQLite，Web 端为 Vue3 + 手写 CSS（不使用第三方 UI 组件库），Android 为 Kotlin + Jetpack Compose，iOS 为 SwiftUI + URLSession + Keychain，三端共用 `/api/v1` HTTP 契约。当前版本 **v0.1.0**，单实例多用户可用：首次启动向导、账户全生命周期、管理后台、离线阅读与增量同步均已落地（构建/测试执行情况见下）。

- 版本与变更：[VERSION](VERSION)、[CHANGELOG.md](CHANGELOG.md)、[v0.1.0 Release Notes](docs/RELEASE-NOTES-v0.1.0.md)
- 文档索引：[docs/README.md](docs/README.md)

## 特性

**订阅与抓取**

- 文件夹、订阅 CRUD；OPML 导入/导出。
- RSS 2.0 / Atom / JSON Feed 解析；HTML 白名单清洗；相对 URL 图片重写。
- 条件请求（ETag / Last-Modified）、TTL 调度、4 路并发、指数退避、失败计数、410 静音。
- GUID 策略与兜底（缺失/重复时降级），源内唯一去重，内容哈希与内容版本。

**阅读与同步**

- 文章列表（文件夹/订阅/状态/搜索/ids/游标）、详情、ETag 304、批量补水。
- 已读/收藏、批量状态、`mark-all-read` 异步任务；写操作带 `mutation_id` 幂等键。
- 游标增量同步：bootstrap（快照分页）/ changes / status、长轮询、墓碑事件、`since_seq` 边界与重置错误。
- `sync_changes` 自动清理与 `oldest_retained_seq` 前移。

**离线**

- Web 端 outbox：断网写操作入库，恢复后按序重放，服务端响应收敛（含 401 停止、404 丢弃等分支）。
- 文章正文/列表本地缓存；图片走懒代理，首次访问落盘后离线可读。

**全文、媒体与搜索**

- Readability 正文抽取（失败回退 Feed 原文），图片重写为 `/api/v1/assets/{id}`。
- 图片代理：ETag、304、大小/类型限制、路径逃逸防护、按用户可见性校验。
- SQLite FTS5（trigram）标题/正文搜索，索引随写入同步并可 optimize。

**WebSub**

- 订阅、challenge 校验、HMAC 验签、payload 去重、lease 续期与重订阅失败回退轮询。
- secret 以 AES-256-GCM 存库（`RSS_SECRET_KEY` 或密钥文件），启动校验。

**账户与安全**

- 首次启动无内置密码：`/setup` 向导创建第一个管理员；也可用 `RSS_ADMIN_PASSWORD` 预置。
- 自助注册（默认关闭，管理员在设置中开启）、登录/登出、改密（吊销其他会话与设备令牌）、会话列表与吊销、账户停用与软删除。
- 密码找回：管理员签发一次性令牌，或用户凭邮箱自助申请；30 分钟过期、单次使用、重新签发即作废旧令牌；默认 Mailer 写服务端日志，可替换为自定义发送器。
- 管理后台：用户管理（分页/搜索/角色/状态/删除、签发一次性重置令牌，最后一个管理员受保护）、系统设置（站点名、注册开关）、操作审计与登录审计（分页）。
- bcrypt 密码；session cookie（HttpOnly / SameSite=Strict / 写请求 Origin 校验）；设备 Bearer token 只存 SHA-256，可撤销；停用/删除用户立即失效全部凭据。
- API 与登录分别令牌桶限流；登录成功/失败写 `auth_audit`（IP 只存哈希），管理操作写 `audit_log`。
- SSRF 防护（仅 http/https、拒绝私有与回环地址、重定向逐跳校验）；CSP/HSTS/Referrer-Policy/Permissions-Policy/COOP/CORP/nosniff。
- 所有用户态查询带 `user_id`；文章、assets、jobs、订阅均做跨用户隔离校验。

**Web 端**

- 登录、订阅与文件夹、文章列表/正文、已读/收藏、全文按钮、服务端搜索、实时与待验证徽标。
- 手写 CSS，统一 `--ds-*` 设计变量；无玻璃拟态、装饰性渐变、3D 效果。

**Android / iOS 原生客户端**

- 共用 `/api/v1`：设备令牌登录、订阅列表、文章列表/详情、已读/收藏、服务端搜索、全文抓取。
- 离线优先：本地正文与元数据缓存、图片落盘、断网可读；bootstrap 分页 + 增量游标与墓碑；`mutation_id` 幂等 outbox，401 停止且不清缓存。
- Android：Kotlin + Compose + Room + OkHttp；iOS：SwiftUI + URLSession + Keychain。
- 两端 UI 均映射 `--ds-*` 设计变量，无玻璃拟态、装饰性渐变、3D 效果与组件内硬编码色值。

**兼容层**

- GReader 最小子集：`ClientLogin`、`token`、`subscription/list`、`unread-count`、`edit-tag`。不承诺全量客户端兼容，不支持 `stream/contents`。

## 架构

```text
             ┌───────────────────────────── Web 端（Vue3 / Vite）─────────────────────────────┐
             │  登录 · 订阅 · 列表/正文 · 已读收藏 · 搜索 · 全文 · localStorage 缓存 + outbox  │
             └───────────────────────────────────┬─────────────────────────────────────────────┘
                                                 │ /api/v1（Bearer / Cookie）、/reader/api/0
┌────────────────────────────────────────────────▼──────────────────────────────────────────────┐
│ 单个 Go 进程（cmd/rssd）                                                                       │
│                                                                                               │
│  internal/server  路由与鉴权（ServeMux 方法/路径模式）· 限流 · 安全响应头 · 静态资源（go:embed）│
│                   ├─ 调度器：到期源、4 路并发、TTL、退避、410 静音                            │
│                   ├─ 长轮询：查询 → 注册通知 → 复查 → 等待（不持有事务）                       │
│                   ├─ 图片代理 /assets/{id}：同源取图、落盘缓存、ETag 304                       │
│                   └─ WebSub callback：challenge + HMAC 验签 → 触发抓取                         │
│                                                                                               │
│  internal/feed    HTTP 抓取（SSRF / 超时 / 大小限制）· Feed 解析 · HTML 清洗 · GUID · readability│
│                                                                                               │
│  internal/store   database/sql + SQLite（modernc，无 CGO）                                     │
│                   schema.sql · 文章/订阅/媒体 · 同步序列与墓碑 · 幂等键 · 任务表 · FTS5 · 审计  │
└────────────────────────────────────────────────┬──────────────────────────────────────────────┘
                                                 │
                                    data/rss.db（SQLite，WAL）
                                    data/assets/...（媒体文件）
```

关键取舍：

- **单二进制交付**：Web 构建产物经 `go:embed` 打进 `rssd`，部署只需一个可执行文件加数据目录。
- **无 ORM、无第三方 router**：`store` 直接用 `database/sql`，`server` 用 Go 1.22+ `ServeMux` 的方法/路径模式；热点路径可读、可测、可优化。
- **读写分离建模**：列表只查元数据，正文单独存 `article_bodies`，避免大字段拖慢分页。
- **keyset 分页**：游标为不透明 `published_at|id`，避免深分页 offset 扫描。
- **批量入库**：抓取循环使用单事务批量 upsert，显著高于逐篇事务。
- **错误契约统一**：`application/problem+json`，带稳定 `code` 字段。

详细阶段设计与验收记录见 [docs/](docs/README.md)。

## 目录

```text
cmd/rssd/             # 服务端入口（配置、启动、优雅退出）
cmd/rss-import/       # FreshRSS SQLite 迁移 CLI
internal/feed/        # 抓取、SSRF、条件请求、Feed 解析、HTML 清洗、GUID、readability
internal/store/       # SQLite schema、文章/订阅/媒体、同步序列、幂等、任务、FTS5、审计
internal/server/      # 路由、鉴权、限流、调度、长轮询、图片代理、WebSub、GReader、静态资源
internal/server/dist/ # Vite 构建产物（构建期生成，不入库）
internal/migrate/     # FreshRSS 迁移实现与测试
web/                  # Vue3 + Vite + 手写 CSS（无第三方 UI 库）
deploy/               # systemd unit、env 示例、部署说明
scripts/              # test / perf / bench / backup / restore
docs/                 # 阶段计划、性能、Bug、迁移、交付与 Release Notes
clients/
├── android/          # Kotlin + Compose + Room + OkHttp（含 JVM 单测与 Compose UI 测试）
├── ios/              # SwiftUI + URLSession + Keychain（Xcode 工程 + XCTest）
└── README.md         # 三端契约、构建步骤与实测结果
```

## 快速开始（从零到可用）

要求：Go 1.26+；Web 构建需要 Node 20+（本环境实测 Node 22 / npm 10）。

### 方式一：一键脚本（推荐）

```sh
git clone <repo> && cd rss-reader
./scripts/quickstart.sh
```

脚本会安装 Web 依赖、构建 Web 与单二进制（`bin/rssd`），再以 `./data` 为数据目录启动。

打开 <http://127.0.0.1:8080>：首次启动没有账户，页面进入**创建管理员向导**，设置站点名称、管理员邮箱与密码后即完成初始化并自动登录。

- 想跳过向导、预置管理员：`RSS_ADMIN_EMAIL=owner@example.com RSS_ADMIN_PASSWORD='至少8位' ./scripts/quickstart.sh`
- 再次启动会直接使用已有数据与账户；管理员可在「管理 → 用户」继续创建账户

### 方式二：Docker Compose

```sh
docker compose up -d --build
# 打开 http://127.0.0.1:8080/setup 完成首次初始化
```

数据在命名卷 `rss-data`。容器以 UID/GID 10001 非 root 运行、只读根文件系统、丢弃全部 capability。启用 WebSub 时再设置 `RSS_BASE_URL` 与 `RSS_SECRET_KEY`（`openssl rand -base64 32`）。

### 方式三：手动构建

```sh
cd web && npm ci && npm run build && cd ..
go build -o bin/rssd ./cmd/rssd
./bin/rssd          # 默认 :8080，数据库 ./data/rss.db，媒体目录 ./data
```

`go:embed` 要求 `internal/server/dist/` 存在，否则 `go build` 会报 `pattern dist: no matching files found`——先构建 Web 即可。

### 初始化之后

1. 「账户」页：修改密码、查看并吊销登录会话/设备令牌、停用或删除账户（改密与删除会吊销其他凭据）。
2. 管理员「管理」页：
   - 用户：创建、搜索、分页浏览，调整角色/状态，删除账户（最后一个管理员受保护）
   - 设置：站点名称、是否开放自助注册
   - 审计：操作审计与登录审计，均支持分页
3. 回到首页粘贴 Feed URL 开始订阅；离线阅读、增量同步与图片缓存对三端一致。

### Web 开发模式（前后端分离）

```sh
# 终端 1：后端
go run ./cmd/rssd

# 终端 2：Vite dev server，/api 代理到 127.0.0.1:8080
cd web && npm ci && npm run dev   # http://127.0.0.1:5173
```

代理目标可用 `VITE_API_PROXY` 覆盖。

### 配置

| 参数 | 环境变量 | 默认 | 说明 |
|---|---|---|---|
| `-addr` | `RSS_ADDR` | `:8080` | 监听地址 |
| `-db` | `RSS_DB` | `./data/rss.db` | SQLite 文件 |
| `-data` | `RSS_DATA_DIR` | `./data` | 图片等媒体目录 |
| `-admin-email` | `RSS_ADMIN_EMAIL` | `admin@example.com` | 预置管理员邮箱（仅配合密码使用） |
| `-admin-password` | `RSS_ADMIN_PASSWORD` | 空 | 预置管理员密码；**空则进入首次启动向导** |
| `-allow-private` | `RSS_ALLOW_PRIVATE` | `false` | 允许私有/回环地址（仅测试） |
| `-change-retention` | `RSS_CHANGE_RETENTION` | `720h` | `sync_changes` 保留窗口 |
| `-cleanup-interval` | `RSS_CLEANUP_INTERVAL` | `1h` | 清理任务周期 |
| `-base-url` | `RSS_BASE_URL` | 空 | WebSub 回调公网地址；空则关闭 WebSub |
| — | `RSS_SECRET_KEY` | 空 | 32 字节原文或 base64 密钥；启用 WebSub 时必填 |
| `-secret-key-file` | `RSS_SECRET_KEY_FILE` | 空 | 密钥文件（与 env 二选一） |

### 测试

```sh
./scripts/test.sh   # Web 测试 + go test -short + go vet + golangci-lint
./scripts/perf.sh   # 性能验收门槛（RUN_PERF=1）
./scripts/bench.sh  # 解析/入库/列表基准

cd web && npm test                 # outbox（node --test）+ 组件测试（Vitest + Testing Library）
cd clients/android && ./gradlew testDebugUnitTest assembleDebug
cd clients/ios && xcodebuild -project RssReader.xcodeproj -scheme RssReader test   # 需要 macOS
```

当前 lint 与测试的实际结果见「[AI 协作开发](#ai-协作开发)」。

## 三端客户端

三个客户端共用同一套 `/api/v1`，差异只在 UI 技术与本地存储：

| | Web | Android | iOS |
|---|---|---|---|
| 技术 | Vue3 + Vite + 手写 CSS | Kotlin 2.0 + Compose (M3) + Room + OkHttp | SwiftUI + URLSession + Keychain |
| 登录 | 会话 cookie（SameSite=Strict） | 设备令牌（EncryptedSharedPreferences） | 设备令牌（Keychain） |
| 离线正文 | localStorage 缓存 | Room `bodies` | `bodies/<id>.json` |
| 离线图片 | 浏览器缓存 + `/assets/{id}` | `filesDir/images/<sha256>` | `images/<sha256>.img`，渲染时内联 data URI |
| 写操作 | outbox（localStorage） | Room `pending_ops` | `outbox.json` |
| 增量同步 | — | bootstrap + `sync/changes` | bootstrap + `sync/changes` |
| 目录 | `web/` | `clients/android/` | `clients/ios/` |

- 契约、离线与冲突策略、构建步骤、逐项测试结果：[clients/README.md](clients/README.md)
- 仓库没有 `spec/openapi.yaml`；客户端按 `internal/server` 路由与 `internal/store` 响应结构实现，字段映射表见 `clients/README.md`。
- Android 已在本环境完成 `assembleDebug` 与 JVM 单测；Compose UI 测试已编译，因无 KVM 未在模拟器执行。iOS 工程与 XCTest 完整，但本环境无 Xcode，**未编译**，仅通过 `swiftc -parse` 语法检查。

## API 概览

默认前缀 `/api/v1`。Web 端使用会话 cookie；CLI 与移动端使用设备 token：

```sh
BASE=http://127.0.0.1:8080/api/v1
TOKEN=$(curl -sS -X POST $BASE/auth/tokens \
  -H 'Content-Type: application/json' \
  -d '{"email":"owner@example.com","password":"你的密码","name":"cli"}' \
  | python3 -c 'import sys,json;print(json.load(sys.stdin)["token"])')

curl -sS "$BASE/articles?state=unread&limit=50" -H "Authorization: Bearer $TOKEN"
```

| 分组 | 端点 | 说明 |
|---|---|---|
| 元信息 | `GET /meta` | API 版本、`needs_setup`、注册开关、站点名、能力开关、限额 |
| 初始化 | `POST /setup` | 无用户时创建首个管理员（仅首次） |
| 认证 | `POST /auth/register`、`POST /auth/login`、`POST /auth/logout`、`POST /auth/tokens`、`DELETE /auth/tokens/{id}`、`GET /me` | 注册（需开启）、会话登录/登出、设备令牌签发/撤销、当前用户 |
| 账户 | `PATCH/DELETE /me`、`POST /me/password`、`GET /me/sessions`、`DELETE /me/sessions/{id}`、`DELETE /me/sessions`、`GET /me/tokens` | 自助停用/删除、改密、会话与设备令牌管理 |
| 管理 | `GET/POST /admin/users`、`PATCH/DELETE /admin/users/{id}`、`GET/PATCH /admin/settings`、`GET /admin/audit-log` | 用户管理（分页）、系统设置、操作审计 |
| 审计 | `GET /admin/auth-audit` | 登录成功/失败记录（管理员，分页） |
| 文件夹 | `GET/POST /folders`、`PATCH/DELETE /folders/{id}` | CRUD；删除后订阅移入未分类并产生同步事件 |
| 订阅 | `GET/POST /subscriptions`、`GET/PATCH/DELETE /subscriptions/{id}` | CRUD、单源刷新 |
| 订阅批量 | `POST /subscriptions/import`、`GET /subscriptions/export` | OPML 导入/导出 |
| 文章 | `GET /articles`、`GET /articles/{id}`、`POST /articles/batch` | 列表（`folder_id`/`subscription_id`/`state`/`q`/`ids`/`cursor`/`limit`/`published_after`/`published_before`）、详情、批量补水 |
| 状态 | `PATCH /articles/{id}/state`、`POST /articles/state:batch`、`POST /articles/mark-all-read` | 已读/收藏、批量、异步全标已读（幂等键 `mutation_id`） |
| 全文/media | `POST /articles/{id}/fulltext`、`GET /articles/{id}/assets`、`GET /assets/{id}` | 全文任务、文章媒体清单、图片代理 |
| 同步 | `GET /sync/bootstrap`、`GET /sync/changes`、`GET /sync/status` | 快照分页、增量（`wait` 长轮询）、序列状态 |
| 任务 | `GET /jobs/{id}` | 异步任务状态 |
| WebSub | `GET/POST /websub/callback` | challenge 与 push 回调 |
| GReader | `/accounts/ClientLogin`、`/reader/api/0/{token,subscription/list,unread-count,edit-tag}` | 最小兼容子集（`/api/v1` 下另有别名） |

限额（`GET /meta`）：单次批量状态 200、文章批量补水 50、`sync/changes` 最多 1000、长轮询最长 25 秒、单图 10 MiB、OPML 最多 1000 条、管理列表单页 200。

错误统一为 `application/problem+json`，含稳定 `code`（如 `validation_failed`、`rate_limited`、`last_admin_protected`）。分页统一 `limit` + `cursor` + `next_cursor`，写状态使用 `mutation_id` + `Idempotency-Key` 幂等。

完整请求/响应、错误码表与 curl 示例见 **[docs/API.md](docs/API.md)**。

## 部署

完整步骤与安全选项见 [deploy/README.md](deploy/README.md)。

### Docker

```sh
docker compose up -d --build
# 首次启动：打开 http://127.0.0.1:8080/setup 创建管理员
```

- 可选：`RSS_ADMIN_EMAIL` + `RSS_ADMIN_PASSWORD`（≥8 位）预置管理员，跳过向导。
- WebSub 可选：设置 `RSS_BASE_URL` 与 `RSS_SECRET_KEY`（`openssl rand -base64 32`）；不设置则关闭 WebSub。
- 数据在命名卷 `rss-data` 的 `/data`；容器以 UID/GID 10001 非 root 运行，只读根文件系统，`/tmp` 为 tmpfs，丢弃全部 capability。

### systemd

```sh
sudo install -m 0755 bin/rssd /usr/local/bin/rssd
sudo useradd --system --home /var/lib/rss-reader --shell /usr/sbin/nologin rssreader
sudo install -d -m 0700 -o rssreader -g rssreader /var/lib/rss-reader
sudo cp deploy/rss-reader.env.example /etc/rss-reader/rss-reader.env
sudo cp deploy/rss-reader.service /etc/systemd/system/rss-reader.service
sudo systemctl daemon-reload && sudo systemctl enable --now rss-reader
```

Unit 使用 `StateDirectory=rss-reader`、`ProtectSystem=strict`、`NoNewPrivileges`、`PrivateTmp`，仅允许写 `/var/lib/rss-reader`。

### 反向代理与备份

- 由反代终止 TLS 并转发到 `127.0.0.1:8080`；HSTS 仅在 TLS 或 `X-Forwarded-Proto: https` 时发送。
- WebSub 的 `RSS_BASE_URL` 必须是对外可达的 HTTPS 地址，回调路径 `/api/v1/websub/callback`。
- 在线一致性备份（SQLite `VACUUM INTO` + assets）与恢复：

```sh
RSS_DB=/var/lib/rss-reader/rss.db RSS_DATA_DIR=/var/lib/rss-reader \
  ./scripts/backup.sh /var/backups/rss-reader
```

备份不包含 `secret.key`、env 文件与 TLS 证书，请单独备份密钥。

> Docker 镜像构建与 systemd 实际启动尚未在真实环境验证，见 [Release Notes](docs/RELEASE-NOTES-v0.1.0.md)。

## 从 FreshRSS / OPML 迁移

详见 [docs/MIGRATION.md](docs/MIGRATION.md)。

**OPML（先做这一步）**

```sh
curl -sS -X POST http://127.0.0.1:8080/api/v1/subscriptions/import \
  -H "Authorization: Bearer $TOKEN" \
  -F "file=@freshrss.opml" -F "folder_id="
```

支持嵌套文件夹、`xmlUrl` 订阅、同 URL 去重、最多 1000 条。OPML 不包含已读/收藏状态，这是格式边界。

**FreshRSS SQLite（需要已读/收藏时）**

```sh
go run ./cmd/rss-import \
  -db ./data/rss.db \
  -data ./data \
  -email admin@example.com \
  -freshrss /path/to/freshrss/data/users/<user>/db.sqlite \
  -fetch=true
```

输出统计示例：`{"folders":3,"subscriptions":42,"fetched":1200,"read":800,"starred":12,"unmatched":40,"skipped_states":0}`

迁移边界：

- `-fetch=true` 才会抓取文章并按 GUID 匹配已读/收藏；`-fetch=false` 只导订阅。
- 只按**确切 GUID** 匹配，不做标题模糊匹配；不匹配计入 `unmatched`。
- 只迁移当前 Feed 窗口内的文章；标签、智能分类、分享等不迁移。
- 只支持 SQLite 版 FreshRSS（MySQL/PostgreSQL 需先导出为 SQLite）。
- 建议停服务或在维护窗口执行，避免与调度器并发抓同一源。
- 真实 FreshRSS 实例的 schema/编码差异尚未实测，见 Release Notes。

## 性能数字

以下为 `docs/PERFORMANCE.md` 记录的本机实测值（非估算）：

| 指标 | 预算 | 实测 |
|---|---|---|
| `GET /articles?limit=50`（10 万篇，100 次） | p95 ≤ 200 ms | p50 **70.1 ms** / p95 **85.4 ms** |
| `GET /articles?q=...`（10 万篇，50 次，FTS5） | p95 ≤ 200 ms | p50 **0.60 ms** / p95 **0.67 ms** |
| 进程 RSS（同上） | ≤ 256 MiB | **28 MiB** |
| 抓取入库吞吐（100 篇） | ≥ 50 篇/秒 | **2793 篇/秒** |
| Readability 抽取 | 记录趋势 | **0.68 ms/op**，272 KB/op |
| 解析 1000 篇 Feed | 记录趋势 | **23.9 ms**，29.5 MB allocs |
| 批量入库 vs 逐篇 | 批量应显著更快 | **3822 /s vs 374 /s** |
| 10 万篇列表：keyset vs offset | 记录趋势 | **130.8 ms vs 190.6 ms** |

环境：5 vCPU AMD EPYC 9Y24、10 GB RAM、SQLite 3.46、Go 1.26.0；抓取基准使用进程内 `httptest`，**不含公网 DNS/TLS/RTT**。本仓库整理时在同一类环境复跑门槛同样通过（list p95 78.7 ms、search p95 1.20 ms、抓取 2394 篇/秒、RSS 28 MiB），差异属机器波动。复现命令：

```sh
./scripts/perf.sh
./scripts/bench.sh
```

未做：公网抓取基准、1000 并发 API 压测、大账号 bootstrap 压测、`go test -race`（环境缺 gcc/CGO）。

## 版本

当前 **v0.1.0**（见 [VERSION](VERSION)），语义化版本从 0.1.0 起算。

- 变更记录：[CHANGELOG.md](CHANGELOG.md)
- 发布范围与未验证项：[docs/RELEASE-NOTES-v0.1.0.md](docs/RELEASE-NOTES-v0.1.0.md)
- 阶段记录：[Phase 0](docs/PHASE0.md) · [Phase 1](docs/PHASE1.md) · [Phase 2](docs/PHASE2.md) · [Phase 3](docs/PHASE3.md) · [交付清单](docs/DELIVERY.md)

## 许可证

GNU General Public License v3.0，全文见 [LICENSE](LICENSE)。

若不计划以 GPL-3.0 发布，请在正式对外发布前由项目所有者确认许可证并替换该文件；本仓库未额外引入其他许可声明。

## AI 协作开发

本仓库的代码、测试与文档主要由 AI Agent 在人类设定的技术方向（Go + SQLite + Vue3；离线优先；不做插件体系）下实现。以下区分「已验证」「未验证」与「需人工复核」，不做能力夸大。

**AI Agent 完成的部分**

- 服务端全部实现：抓取/解析/清洗、SQLite schema 与查询、同步协议、长轮询、图片代理、全文抽取、WebSub、FTS5、限流与审计、GReader 最小子集。
- 测试：Go 单测覆盖 store/feed/server/migrate；Web outbox 的 Node 测试与 Vitest 流程测试（登录、订阅、离线 outbox、首次引导、注册、账户、管理后台）；Android JVM 单测与 Compose UI 测试；iOS XCTest；性能门槛测试（`RUN_PERF=1`）。
- Web 端 Vue3 界面与手写 CSS（`--ds-*` 变量体系）；Android Compose 与 iOS SwiftUI 客户端（共用同一 HTTP 契约，映射同一套 `--ds-*` tokens）。
- 部署与运维脚本、阶段文档、性能优化记录（含前后对比数据）。
- 文档整理：README、CHANGELOG、VERSION、docs 索引与本 Release Notes。

**测试与 lint 实际结果（本环境实测，2026-12-15）**

| 项 | 命令 | 结果 |
|---|---|---|
| Go 单测 | `go test ./...` | 54 个测试函数通过（feed / store / server / migrate；含 API 契约、账户/管理、密码找回、store 生命周期） |
| 静态检查 | `go vet ./...` | 无输出 |
| Web 测试 | `cd web && npm test` | outbox 8/8 + Vitest 流程 17/17 通过 |
| Web 构建 | `npm run build` | 成功（产物到 `internal/server/dist`） |
| Android 构建 | `./gradlew assembleDebug` | 成功（`app-debug.apk`，18 MB） |
| Android 单测 | `./gradlew testDebugUnitTest` | 24/24 通过（含账户兼容 7） |
| Android UI 测试 | `./gradlew assembleDebugAndroidTest` | 编译通过；**未执行**（无 `/dev/kvm`，无模拟器） |
| iOS | `swiftc -parse` 全部源文件 | 23/23 语法通过；**未编译**（无 Xcode/macOS） |
| golangci-lint | `golangci-lint run`（v2.16.0，默认规则集） | **0 issues**（基线已清零，未用 nolint/关闭规则） |
| race 检测 | `CGO_ENABLED=1 go test -race ./...` | **未执行**：环境无 gcc/CGO |
| 性能门槛 | `RUN_PERF=1` 三项 | 通过（数字见上节） |

golangci-lint 的 35 个问题集中在未检查的 `Close()` 返回值（`rows.Close()`、`resp.Body.Close()`）与 3 个 staticcheck 风格建议（`QF1001`、`QF1003`、`QF1012`）。这些**未通过关闭规则或写 `//nolint` 豁免**，也未在本次整理中顺手修改代码，保留为待修复项。

**需人工复核的点**

1. **Docker 实际构建与运行**：本环境无 `docker`，Dockerfile/compose 仅做人工审查；非 root 卷权限依赖镜像初始化，需在目标机验证。
2. **systemd 实际启动**：无 systemd 主机，仅 `systemd-analyze verify` 语法通过。
3. **真实 FreshRSS 迁移**：只有 Fake SQLite fixture + mock feed 的测试；不同 FreshRSS 版本的表结构、GUID 策略、编码差异未实测。
4. **真实 WebSub hub 互通**：用 mock hub 验证协议，未对接公网 hub（Google/Feedly 等），lease 与重订阅的真实行为待验证。
5. **iOS / Android**：Android 已 `assembleDebug` + JVM 单测通过，Compose UI 测试仅编译（无 KVM）；iOS 工程/XCTest 完整但**未编译**（无 Xcode），仅 `swiftc -parse` 通过，类型与真机行为待验证。
6. **并发与竞态**：`-race` 未跑；限流为单进程内存桶，多实例部署需前置网关或外部存储。
7. **GReader 兼容**：仅最小子集，未用真实第三方客户端做互通回归。
8. **许可证**：仓库内已有 GPL-3.0 文本，但发布方式（是否开源、是否保留 GPL）需项目所有者确认。
9. **lint 清理**：上述 35 个 errcheck/staticcheck 问题需在后续提交中修复，修复时不应关闭规则。
