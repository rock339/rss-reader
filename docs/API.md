# API 文档（`/api/v1`）

面向自建实例与客户端的 HTTP API 参考。所有端点挂在 `/api/v1` 下（GReader 兼容层除外）。JSON 使用 UTF-8，时间为 RFC 3339 UTC，ID 为 UUIDv7 字符串。

- 错误统一为 `application/problem+json`，含稳定 `code`
- 分页统一 `limit` + `cursor` + `next_cursor`
- 写操作状态变更使用 `mutation_id` + `Idempotency-Key` 幂等
- 服务端单进程内存限流；多实例部署需前置网关

## 1. 认证

实例支持两种凭据，可同时存在：

| 方式 | 用途 | 传递 |
|---|---|---|
| 会话 cookie | Web 控制台 | `rss_session`（HttpOnly / SameSite=Strict / Secure 由 HTTPS 决定） |
| 设备令牌 | CLI、Android、iOS | `Authorization: Bearer <token>` |

会话 cookie 的写请求（POST/PATCH/PUT/DELETE）会校验 `Origin` 与 `Host` 一致，跨站请求返回 `403 csrf_origin_mismatch`。设备令牌不受此限制。

### 首次启动

全新实例没有账户，`GET /meta` 返回 `needs_setup: true`，此时只能调用：

```http
POST /api/v1/setup
Content-Type: application/json

{"email": "owner@example.com", "password": "至少 8 位", "site_name": "我的阅读器"}
```

成功后创建第一个管理员并直接写入会话 cookie，返回 `201`：

```json
{"user": {"id": "…", "email": "owner@example.com", "role": "admin", "status": "active"}, "expires_at": "2027-01-14T10:00:00Z"}
```

- 仅在用户数为 0 时可用；否则 `409 setup_already_completed`
- 若通过 `RSS_ADMIN_PASSWORD` 显式配置了引导管理员，则跳过向导

### 注册与登录

```http
POST /api/v1/auth/register   {"email": "...", "password": "..."}   # 需管理员开启注册
POST /api/v1/auth/login      {"email": "...", "password": "..."}   # 返回 user + 会话 cookie
POST /api/v1/auth/logout                                           # 吊销当前会话/令牌
POST /api/v1/auth/tokens     {"email": "...", "password": "...", "name": "android", "scopes": ["read", "write"]}
```

- 注册默认关闭；`403 registration_disabled`。实例尚无用户时返回 `409 setup_required`
- 登录成功/失败写入登录审计；连续失败受登录限流约束
- `POST /auth/tokens` 返回一次性的 `token`（仅存 SHA-256 哈希），`201`：

```json
{"token": "rss_…", "token_id": "…", "expires_at": "2027-06-13T10:00:00Z", "scopes": ["read", "write"]}
```

### 密码找回（一次性 token）

管理员可以直接为用户签发重置令牌；用户也可以用邮箱自助申请。令牌只存哈希、30 分钟过期、只能使用一次；重新签发会让旧令牌立即失效。使用成功后该用户的所有会话与设备令牌都会被吊销。

```http
# 用户自助申请（无论邮箱是否存在都返回 202）
POST /api/v1/auth/password-reset/request
{"email": "member@example.com"}
→ 202 {"status": "accepted"}

# 管理员签发（返回一次性 token，便于当面/离线交付）
POST /api/v1/admin/users/{id}/password-reset
→ 201 {"user_id": "…", "token": "…", "expires_at": "…", "reset_url": "/reset?token=…"}

# 使用令牌设置新密码
POST /api/v1/auth/password-reset
{"token": "…", "new_password": "至少 8 位"}
→ 204
```

- 自助申请不区分邮箱是否存在，也不区分账号是否停用，避免账号枚举
- 默认 Mailer 把重置链接写入服务端日志（`password reset link issued`）；可替换为自定义 `server.Mailer` 接 SMTP/Webhook
- 错误：令牌无效/过期 `410 reset_token_invalid`；重复使用 `409 reset_token_used`
- 管理操作与完成重置都会写入操作审计（`admin_password_reset`、`password_reset_request`、`password_reset_complete`）

## 2. 统一错误

```json
{
  "type": "https://rss.example.com/problems/validation-failed",
  "title": "Unprocessable Entity",
  "status": 422,
  "detail": "password must be 8..200 characters",
  "instance": "/api/v1/me/password",
  "code": "validation_failed",
  "request_id": "0192…"
}
```

| code | HTTP | 含义 |
|---|---|---|
| `unauthorized` | 401 | 缺少/无效凭据 |
| `forbidden` | 403 | 已登录但无权限（如非管理员） |
| `csrf_origin_mismatch` | 403 | cookie 写请求跨站 |
| `invalid_password` | 403 | 当前密码错误 |
| `registration_disabled` | 403 | 自助注册未开启 |
| `not_found` | 404 | 资源不存在或不属于当前用户 |
| `already_exists` | 409 | 唯一键冲突（邮箱重复等） |
| `setup_already_completed` | 409 | 实例已初始化 |
| `setup_required` | 409 | 尚未完成初始化 |
| `self_action_forbidden` | 409 | 管理接口不允许对自己执行该操作 |
| `last_admin_protected` | 409 | 必须保留至少一个启用状态的管理员 |
| `reset_token_used` | 409 | 重置令牌已被使用 |
| `reset_token_invalid` | 410 | 重置令牌无效或过期 |
| `cursor_ahead` | 409 | `since_seq` 超过服务端序列 |
| `sync_reset_required` | 410 | 游标早于保留窗口，需重新 bootstrap |
| `snapshot_expired` | 410 | bootstrap 快照过期 |
| `rate_limited` | 429 | 触发限流，带 `Retry-After` |
| `validation_failed` | 422 | 参数校验失败 |
| `internal_error` | 500 | 未预期错误 |

所有响应带 `X-Request-Id`；可与服务端日志对应。

## 3. 分页

列表端点统一使用键集（keyset）分页，避免深分页扫描：

```http
GET /api/v1/admin/users?limit=20&cursor=<next_cursor>
```

```json
{"items": [...], "next_cursor": "MTc5NzI0MjQwMHwwMTky…"}
```

- `limit` 默认与上限见各端点；`cursor` 为不透明字符串
- `next_cursor` 为空表示没有更多
- 非法 cursor 返回 `422 validation_failed`

分页端点：`/admin/users`、`/admin/audit-log`、`/admin/auth-audit`。文章列表使用自己的 `cursor`（`published_at|id`）。

## 4. 幂等

文章状态写入必须带客户端生成的 `mutation_id`，服务端同时接受 `Idempotency-Key` 头：

```http
PATCH /api/v1/articles/{id}/state
Idempotency-Key: 0192e1a4-…

{"mutation_id": "0192e1a4-…", "is_read": true}
```

- 相同 key + 相同请求体：返回首次结果，响应头 `Idempotency-Replayed: true`
- 相同 key + 不同请求体：`409 idempotency_key_reused`
- 批量状态 `POST /articles/state:batch` 使用同一套规则
- `PATCH /folders/{id}` 与 `PATCH /subscriptions/{id}` 支持 `If-Match: <version>`；版本陈旧或并发竞争失败返回 `409 version_conflict`；省略 `If-Match` 时仍执行合并更新
- 其余写接口依赖唯一约束与状态检查（如重复邮箱返回 `already_exists`），客户端可安全重试 `GET`/`PUT` 语义的请求

## 5. 端点

### 5.1 元信息

```http
GET /api/v1/meta
```

```json
{
  "api_version": "v1",
  "server_time": "2026-12-15T02:00:00Z",
  "needs_setup": false,
  "registration": false,
  "site_name": "RSS Reader",
  "features": {"long_poll": true, "sync_bootstrap": true, "assets": true, "opml": true, "fulltext": true, "websub": false, "search": true, "registration": false, "admin_console": true},
  "limits": {"max_batch_state": 200, "max_article_batch": 50, "sync_changes_max": 1000, "long_poll_max_seconds": 25, "asset_max_bytes": 10485760, "opml_max_entries": 1000, "max_page_size": 200}
}
```

### 5.2 当前账户

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/me` | 当前用户 |
| PATCH | `/me` | 自助停用：`{"status":"disabled","password":"…"}` |
| DELETE | `/me` | 自助删除（软删）：`{"password":"…"}` |
| POST | `/me/password` | 改密：`{"current_password","new_password"}`；吊销其他会话与设备令牌 |
| GET | `/me/sessions` | 会话列表（`current` 标记当前） |
| DELETE | `/me/sessions/{id}` | 吊销指定会话；吊销当前会话会清除 cookie |
| DELETE | `/me/sessions` | 吊销除当前外的全部会话，返回 `{"revoked": n}` |
| GET | `/me/tokens` | 设备令牌列表（名称、作用域、最近使用） |

`/me/sessions` 响应示例：

```json
{"items": [{
  "id": "…", "user_agent": "Mozilla/5.0 …", "ip_hash": "…",
  "created_at": "2026-12-15T01:00:00Z",
  "last_seen_at": "2026-12-15T02:00:00Z",
  "expires_at": "2027-01-14T01:00:00Z",
  "current": true
}]}
```

### 5.3 订阅与文章

| 分组 | 端点 |
|---|---|
| 文件夹 | `GET/POST /folders`、`PATCH/DELETE /folders/{id}` |
| 订阅 | `GET/POST /subscriptions`、`GET/PATCH/DELETE /subscriptions/{id}`、`POST /subscriptions/{id}/refresh` |
| OPML | `POST /subscriptions/import`、`GET /subscriptions/export` |
| 文章 | `GET /articles`（`folder_id`/`subscription_id`/`state`/`q`/`ids`/`cursor`/`limit`/`published_after`/`published_before`） |
| 详情 | `GET /articles/{id}`（支持 `If-None-Match` → `304`） |
| 状态 | `PATCH /articles/{id}/state`、`POST /articles/state:batch`、`POST /articles/mark-all-read` |
| 全文/媒体 | `POST /articles/{id}/fulltext`、`GET /articles/{id}/assets`、`GET /assets/{id}` |

文章列表 `limit` 1..200（默认 50），返回 `{items, next_cursor, has_more, server_seq}`。详情响应带 `ETag` 与 `content_html`（已清洗，图片重写为 `/api/v1/assets/{id}`）。

订阅的 `retention_days` / `max_articles` 在创建和更新时生效：创建请求省略时分别为 90 / 1000，显式传 `0` 表示不限；更新时 `0` 同样表示不限。过期或超出条数的**未收藏**文章会对该用户隐藏并产生 `article/delete` 同步事件，不会直接删除其他订阅者仍可见的共享文章。抓取后与小时级维护任务都会执行该策略；只有所有有效用户都不可见且无人收藏的全局文章才会被物理回收。淘汰视为从当前账户移除，调大限额不会自动恢复；删除并重新订阅该源会清除该用户对此源的历史淘汰记录。

图片代理响应为 `Cache-Control: private`，因为同一资源只对能看到引用文章的用户开放。

### 5.4 增量同步

```http
GET /api/v1/sync/bootstrap                       # 第一页：folders + subscriptions + 100 篇文章
GET /api/v1/sync/bootstrap?snapshot_id=…&cursor=… # 后续页
GET /api/v1/sync/changes?since_seq=42&limit=500&wait=25
GET /api/v1/sync/status
```

- 快照 TTL 10 分钟，过期返回 `410 snapshot_expired`，需从头开始
- `changes` 的 `next_seq` 与 `X-Sync-Seq` 为同一游标；`410 sync_reset_required` 的 `meta` 含 `oldest_retained_seq`
- 变更类型：`article`（含 `op:delete` 墓碑）、`article_state`、`bulk_article_state`、`subscription`、`folder`
- `wait` 长轮询最长 25 秒；同一用户并发等待超过 2 个返回 `429 too_many_waiters`

### 5.5 管理后台（仅 `role=admin`）

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/admin/users` | 分页用户列表；`q` 邮箱搜索、`status` 过滤 |
| POST | `/admin/users` | `{"email","password","role":"user|admin"}` 创建 |
| PATCH | `/admin/users/{id}` | `{"role?","status?","quota_bytes?"}`；不能改自己的角色/状态；`quota_bytes=0` 表示不限，调小配额会立即按由旧到新淘汰未收藏文章 |
| DELETE | `/admin/users/{id}` | 软删除并吊销全部凭据；不能删除自己 |
| POST | `/admin/users/{id}/password-reset` | 签发一次性重置令牌（30 分钟、单次使用） |
| GET | `/admin/settings` | `{"site_name","allow_registration"}` |
| PATCH | `/admin/settings` | 同上，字段可选 |
| GET | `/admin/audit-log` | 管理/账户操作审计，分页 |
| GET | `/admin/auth-audit` | 登录尝试审计，分页 |

用户列表项：

```json
{
  "id": "…", "email": "member@example.com", "role": "user", "status": "active",
  "quota_bytes": 0, "used_bytes": 0,
  "created_at": "2026-12-15T01:00:00Z", "updated_at": "2026-12-15T02:00:00Z",
  "active_sessions": 2
}
```

`used_bytes` 是该用户当前可见正文与去重后已缓存媒体的逻辑用量，不代表共享媒体的全局磁盘占用。

审计项：

```json
{"id": "…", "actor_id": "…", "action": "user_create", "target_type": "user", "target_id": "…", "detail": "role=user", "ip_hash": "…", "created_at": "…"}
```

登录审计项：`{id, email, user_id, ip_hash, success, reason, created_at}`，`reason` 例如 `ok`、`invalid_credentials`、`rate_limited`。

### 5.6 任务与 WebSub

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/jobs/{id}` | 异步任务（刷新源、全标已读、全文） |
| GET/POST | `/websub/callback` | WebSub challenge 与推送（需 `RSS_BASE_URL` + 密钥） |
| GET/POST | `/reader/api/0/…`、`/accounts/ClientLogin` | GReader 最小兼容子集 |

## 6. 限流

- API 与登录分别使用令牌桶；响应带 `X-RateLimit-Limit`、`X-RateLimit-Remaining`、`X-RateLimit-Reset`
- 触发后 `429 rate_limited` + `Retry-After`
- `setup`、`register`、`login`、`auth/tokens` 共用登录桶（默认 30/分钟，突发 10）
- 默认 API 桶 6000/分钟，突发 1000

## 7. curl 示例

```sh
BASE=http://127.0.0.1:8080/api/v1

# 设备令牌
TOKEN=$(curl -sS -X POST "$BASE/auth/tokens" -H 'Content-Type: application/json' \
  -d '{"email":"owner@example.com","password":"owner12345","name":"cli"}' \
  | python3 -c 'import sys,json;print(json.load(sys.stdin)["token"])')

# 订阅与列表
curl -sS -X POST "$BASE/subscriptions" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -d '{"url":"https://example.com/feed.xml"}'
curl -sS "$BASE/articles?state=unread&limit=20" -H "Authorization: Bearer $TOKEN"

# 标记已读（幂等）
curl -sS -X PATCH "$BASE/articles/<id>/state" -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' -H "Idempotency-Key: $(uuidgen)" \
  -d "{\"mutation_id\":\"$(uuidgen)\",\"is_read\":true}"

# 管理：用户列表
curl -sS "$BASE/admin/users?limit=20" -H "Authorization: Bearer $TOKEN"

# 密码找回：管理员签发 → 用户设置新密码
RESET=$(curl -sS -X POST "$BASE/admin/users/<user-id>/password-reset" \
  -H "Authorization: Bearer $TOKEN" | python3 -c 'import sys,json;print(json.load(sys.stdin)["token"])')
curl -sS -X POST "$BASE/auth/password-reset" -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RESET\",\"new_password\":\"newpassword12345\"}"
```

## 8. 兼容与版本

- `/api/v1` 在 v1 内保持向后兼容，新增字段不视为破坏性变更；客户端应忽略未知字段
- 错误 `code` 为稳定契约，`detail` 文案可能调整
- 移动端契约细节与离线策略见 [clients/README.md](../clients/README.md)
