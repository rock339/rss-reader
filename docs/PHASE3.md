# Phase 3：安全硬化、GReader 最小兼容与全量回归

> 状态：已实现并通过回归。iOS 只完成环境评估，不新增原生代码。  
> 不提交、不推送；性能门槛、Go 测试/vet/lint、Web `--ds-*` 继续有效。

## 1. WebSub secret AES-GCM

### 1.1 密钥来源

| 来源 | 优先级 | 说明 |
|---|---|---|
| `RSS_SECRET_KEY` | 高 | 32 字节原文，或 32 字节的 base64（Std/URL-safe） |
| `-secret-key-file` / `RSS_SECRET_KEY_FILE` | 低 | 文件内容同上；权限建议 `0600` |

启动校验：

- 配置了 `RSS_BASE_URL`（启用 WebSub）但没有密钥 -> 启动失败；
- 密钥不是 32 字节 / base64 解码后不是 32 字节 -> 启动失败；
- 未启用 WebSub 且没有密钥 -> 允许启动，WebSub 功能关闭。

### 1.2 加密格式

```text
v1:<base64url(nonce || AES-256-GCM ciphertext || tag)>
```

- `websub_subscriptions.secret_ciphertext` 现在真正存密文，不再存明文。
- Hub 订阅、lease 续期、push 验签前在内存解密；日志/API 不返回 secret。
- 密钥轮换：旧密文无法解密 -> 该订阅标 `failed`，下次抓取重新生成 secret 并订阅；不自动批量重加密。

测试：`TestSecretBoxRoundTripAndTamper`、`TestLoadSecretKey`、`TestWebSubRequiresKey`、`TestWebSubSubscribeVerifyAndPush`。

## 2. API 限流与登录失败审计

### 2.1 限流

- 令牌桶，按客户端 IP 分桶；API 与登录分别限流。
- 默认：API `6000/min`、burst `1000`；登录 `30/min`、burst `10`。
- 响应头：`X-RateLimit-Limit/Remaining/Reset`；超限 `429 rate_limited` + `Retry-After`。
- 登录路径：`/api/v1/auth/login`、`/api/v1/auth/tokens`、`/accounts/ClientLogin`（含 `/api/v1` 别名）。
- 登录被限流时写 `rate_limited` 审计。

### 2.2 审计

`auth_audit` 表：`email`、`user_id`、`ip_hash`（SHA-256，不存原 IP）、`success`、`reason`、`created_at`。

- 登录/ClientLogin 成功与失败都记录；失败原因 `invalid_credentials` / `rate_limited`。
- 管理员接口：`GET /api/v1/admin/auth-audit?limit=100`。
- 保留 90 天，由 `CleanupChanges` 清理。
- 密码、token 永不进入审计/日志。

测试：`TestRateLimitReturns429`、`TestLoginFailureAudit`。

## 3. GReader 最小兼容层

路径：

```text
POST /accounts/ClientLogin
GET  /reader/api/0/token
GET  /reader/api/0/subscription/list
GET  /reader/api/0/unread-count
POST /reader/api/0/edit-tag
```

同时提供 `/api/v1/reader/api/0/...` 与 `/api/v1/accounts/ClientLogin` 别名。

### 3.1 认证

- `ClientLogin`（form `Email`/`Passwd`）-> `SID/LSID/Auth` 文本；Auth 即 API token。
- 后续支持 `Authorization: GoogleLogin auth=<token>`。
- `edit-tag` 支持 form `T=<token>`（GReader 客户端习惯）。
- 仍复用同一 `api_tokens` 表，可撤销。

### 3.2 响应

- `token`：返回当前 token 文本。
- `subscription/list`：`feed/{uuid}`、`title`、`categories`（文件夹名）、`url`、`htmlUrl`。
- `unread-count`：每个订阅 + `user/-/state/com.google/reading-list` 总数。
- `edit-tag`：
  - `a=user/-/state/com.google/read` -> 已读；
  - `r=.../read` -> 未读；
  - `a=.../starred` / `r=.../starred` -> 收藏；
  - 返回 `OK`。

### 3.3 明确不支持

- `stream/contents`、`stream/items/ids`、continuation、GReader 复杂标签、社交 `like/broadcast`；
- Fever API；
- 数字 ID 映射（当前直接使用 UUID；如某客户端只接受数字 ID，需后续加 `compat_ids`）。

测试：`TestGReaderMinimalSubset`（ClientLogin、token、订阅列表、未读、edit-tag）。

## 4. 全量回归

```sh
./scripts/test.sh
./scripts/perf.sh
cd web && npm test
```

| 回归项 | 结果 |
|---|---|
| 10 万篇列表 p95 | 85.4 ms（p50 70.1 ms） |
| 10 万篇 FTS 搜索 p95 | 0.67 ms（p50 0.60 ms） |
| 全文 Job（成功/失败回退） | 通过 |
| WebSub（订阅/challenge/HMAC push/重复/续期） | 通过 |
| 离线 outbox（Node 8/8 + headless 断网） | 通过 |
| GReader 最小子集（ClientLogin/token/订阅/未读/edit-tag） | 通过 |
| 进程 RSS | 28 MiB |
| 抓取入库 | 2793 篇/秒 |
| Readability | 0.68 ms/op，272 KB/op |
| Go test / vet / lint | 通过 / 0 issue |

## 5. iOS 环境

见 [IOS-ENV.md](IOS-ENV.md)：当前 Linux 无 Xcode/Swift/xcrun/CocoaPods，无法构建；已列共享 API 边界与 Phase 4 前置条件，不新增 iOS 代码。

## 6. 已知取舍

- 限流是单进程内存桶；多实例需 Redis/网关或按实例分摊。
- 客户端 IP 取 `RemoteAddr`；反向代理部署需在可信层做 X-Forwarded-For 处理（当前不信任该头）。
- GReader 仅最小子集，不承诺全量客户端兼容；ID 为 UUID。
- WebSub secret 轮换需要重新订阅；没有自动批量重加密。
- 审计只覆盖登录/ClientLogin，未覆盖所有管理操作。
EOF