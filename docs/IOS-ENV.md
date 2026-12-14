# iOS 原生环境评估（Phase 3）

> **2026-12-15 更新**：后续已安装 Swift 6.0.3 Linux 工具链，并用 `swiftc -parse` 对 `clients/ios/` 下 21 个 Swift 文件做语法检查（全部通过）。iOS 工程（Xcode 16 格式）、SwiftUI 视图、网络层与 XCTest 均已落地，但本机仍无 Xcode/macOS，**未编译、未运行**；`-parse` 不做类型检查。最新结果见 [../clients/README.md](../clients/README.md)。

> 原始结论：当前沙箱是 Linux，没有 Xcode、Swift、xcrun、CocoaPods，无法构建或运行 iOS。Phase 3 只完成环境与共享 API 边界评估，不创建 iOS 工程、不写代码。

## 1. 本机实测

| 项 | 结果 |
|---|---|
| 操作系统 | Linux（`uname -s`） |
| `xcodebuild` / `xcrun` | 未找到 |
| `swift` / `swiftc` | 未找到 |
| `pod` | 未找到 |
| `/Applications/Xcode.app` | 不存在 |
| 模拟器 / 真机 | 不可用 |

因此无法执行：

```sh
xcodebuild -scheme RSSReader -destination 'platform=iOS Simulator,name=iPhone 16' build
xcodebuild test ...
```

也无法做 SwiftUI Preview、Keychain/App Group、APNs、App Store 签名验证。

## 2. 建议构建链（Phase 4 前置）

| 组件 | 建议 |
|---|---|
| macOS | 14+，CI 使用 macOS runner |
| Xcode | 16+，含 iOS 17/18 SDK |
| Swift | 5.10/6，SwiftUI |
| 最低版本 | iOS 16（建议）；更低的 iOS 15 会增加兼容成本 |
| 本地库 | **GRDB**（SQLite，迁移/事务可控）；若最低 iOS 17 可选 SwiftData |
| 网络 | URLSession + 系统 TLS |
| 图片 | URLCache + 自定义磁盘缓存（按 asset_id） |
| 后台 | BGAppRefreshTask（尽力而为）+ 前台同步 |
| 安全 | Keychain 存 token；ATS 强制 HTTPS |
| 依赖 | 尽量 SwiftPM，不引入 UI 组件库 |

## 3. 共享 API 边界

iOS 与 Android/Web 共用同一套 HTTP 契约，不共享 UI/数据库代码。唯一事实源：

- `spec/openapi.yaml`
- `spec/sync-protocol.md`
- `spec/offline-client-spec.md`

### 3.1 认证

- `POST /api/v1/auth/tokens` -> 一次性 Bearer token；Keychain 保存。
- 401 暂停 outbox，提示重新登录；本地文章不清空。
- token 可撤销；每设备独立。

### 3.2 首次同步

```text
GET /api/v1/sync/bootstrap
GET /api/v1/sync/bootstrap?snapshot_id=...&cursor=...
```

- 100 篇/页；快照 10 分钟；`410 snapshot_expired` 从头开始。
- staging 写入，最后一页原子切换，再 `since_seq=snapshot.seq` 追 changes。

### 3.3 增量同步

```text
GET /api/v1/sync/changes?since_seq=<seq>&limit=500&wait=25
```

- `seq` 每用户单调递增；本地事务成功后才推进。
- 未知 type 停止并提示升级。
- 410：保留 outbox -> 清镜像 -> bootstrap -> 重放。

### 3.4 正文、状态与全文

- `POST /articles/batch`（≤50）补水正文。
- `PATCH /articles/{id}/state`：`mutation_id` + `Idempotency-Key`；服务端到达顺序。
- `POST /articles/state:batch`（≤200）。
- `POST /articles/{id}/fulltext` -> 202 Job；轮询 `/jobs/{id}`；失败回退 Feed 原文。

### 3.5 图片

- HTML 只引用 `/api/v1/assets/{id}`；必须带 Bearer。
- `ETag` + 304；按 asset_id 落盘；LRU + 收藏/当前文件夹 pin。
- 私有源可见性由服务端校验。

### 3.6 搜索

- `GET /articles?q=...`；服务端 FTS5 trigram；客户端只做展示。
- 短查询（<3 字符）走服务端 LIKE。

### 3.7 WebSub

- iOS 不实现 hub；读取 `GET /subscriptions` 的 `websub_status`：
  - `active` -> 显示“实时”；
  - `pending` -> “待验证”；
  - `failed`/`expired` -> 轮询照常。
- 推送可能丢失，仍以 `sync/changes` 收敛。

### 3.8 能力协商

`GET /api/v1/meta` 的 `features`/`limits` 决定入口：
`fulltext`、`websub`、`search`、`long_poll`、`max_article_batch`、`long_poll_max_seconds`。

## 4. 本地模型

| 表 | 关键列 |
|---|---|
| `sync_state` | `server_seq`, `snapshot_id`, `oldest_retained_seq` |
| `subscriptions` | 镜像 + `websub_status` |
| `articles` | 元数据 + `content_version` + `content_state` |
| `article_states` | `is_read`, `is_starred`, pending 标记 |
| `outbox` | `mutation_id`, `article_id`, `patch`, `attempts`, `next_attempt_at` |
| `assets` | `asset_id`, ETag, 本地路径, pin |

## 5. 阻塞项

1. 需要 macOS + Xcode + iOS SDK；Linux 沙箱无法替代。
2. 需要模拟器或真机；CI 需 macOS runner。
3. 需要签名证书/Provisioning Profile；App Store 账号。
4. Keychain/App Group/ATS 的安全配置需在真机验证。
5. APNs（若做推送）需要证书与服务端集成；当前只做长轮询/前台同步。

在完成 macOS/Xcode 环境前，不新增 iOS 代码；共享契约与 Android/iOS 边界以本文件为准。
