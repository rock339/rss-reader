# Android 原生环境评估（Phase 2）

> **2026-12-15 更新**：本文件记录的是 Phase 2 当时的环境结论。后续已在同一沙箱安装 JDK 17（Temurin）、Gradle 8.9 与 Android SDK 35，Android 工程已落在 `clients/android/`，`assembleDebug` 与 JVM 单测实际通过；Compose UI 测试已编译但无 KVM 无法启动模拟器。最新结果见 [../clients/README.md](../clients/README.md)。

> 原始结论：当前沙箱**无法构建 Android**，缺少 JDK、Android SDK、Gradle、Kotlin 与 adb。Phase 2 只完成环境与共享边界评估，不创建 Android 工程、不下载 SDK、不开始实现。

## 1. 本机实测

| 项 | 结果 |
|---|---|
| `java` / `javac` | 未安装 |
| `JAVA_HOME` | 空 |
| `ANDROID_HOME` / `ANDROID_SDK_ROOT` | 空 |
| `gradle` / `kotlinc` / `adb` / `sdkmanager` | 未找到 |
| `/opt/android*`、`~/Android/Sdk` | 不存在 |
| 可用 Node/Go | 有，但与 Android 无关 |

因此无法执行：

```sh
./gradlew assembleDebug
./gradlew testDebugUnitTest
adb install ...
```

当前环境也不能验证 Compose 预览、真机/模拟器、APK 签名与 Play 政策。

## 2. 建议构建链（Phase 3 前置）

| 组件 | 建议 | 说明 |
|---|---|---|
| JDK | 17 或 21 LTS | Gradle/AGP 的稳定组合 |
| Android SDK Platform | 35 或当前稳定版 | `compileSdk` 与 `targetSdk` 对齐 |
| Build Tools | 与 AGP 匹配 | 通过 `sdkmanager` 安装 |
| Gradle | 使用项目 wrapper，不依赖系统 Gradle | CI 可复现 |
| Kotlin | 2.x，与 Compose compiler 对齐 | 版本由 BOM/AGP 约束 |
| UI | Jetpack Compose + Material 3 | 原生实现；不共享 Web 组件 |
| 本地库 | Room + SQLite | 镜像 articles/states/outbox/assets |
| 后台 | WorkManager（≥15 分钟周期）+ 前台同步 | iOS/Android 策略不同 |
| 网络 | OkHttp + 系统 TLS | Bearer token；不依赖 WebView |
| 图片 | Coil 磁盘缓存 + 自定义配额 | 资源 ID 走 `/assets/{id}` |
| 最低版本 | minSdk 26（建议） | 覆盖 WorkManager/Room 现代 API |

所需环境变量（Phase 3）：

```sh
export JAVA_HOME=/path/to/jdk
export ANDROID_HOME=/path/to/android-sdk
export PATH="$ANDROID_HOME/platform-tools:$ANDROID_HOME/cmdline-tools/latest/bin:$PATH"
sdkmanager --licenses
```

## 3. 共享 API 边界

Android 只消费 HTTP API，不共享 Go/Web 代码。唯一契约是 `spec/openapi.yaml` 与 `spec/sync-protocol.md`。

### 3.1 认证

- `POST /api/v1/auth/tokens`：邮箱/密码 + 设备名 -> 一次性 token。
- 之后统一 `Authorization: Bearer <token>`。
- 每设备 token 可单独撤销；token 只存哈希。
- 401：暂停 outbox，提示重新登录；不得清空本地文章。

### 3.2 首次同步（bootstrap 分页）

```text
GET /api/v1/sync/bootstrap
GET /api/v1/sync/bootstrap?snapshot_id=...&cursor=...
```

- 第一页包含 folders/subscriptions + 100 篇文章；后续用 `snapshot_id + cursor`。
- 快照 TTL 10 分钟；`410 snapshot_expired` 必须从头开始。
- 客户端写入 staging，最后一页后原子切换 active，再 `since_seq=snapshot.seq` 追 changes。

### 3.3 增量同步

```text
GET /api/v1/sync/changes?since_seq=<seq>&limit=500&wait=25
```

- `seq` 是每用户单调序列；客户端本地事务提交后才推进。
- `article`/`article_state`/`subscription`/`folder`/`bulk_article_state`。
- 未识别类型必须停止并提示升级，不能跳过。
- `410 sync_reset_required`：保留 outbox -> 清镜像 -> bootstrap -> 重放。

### 3.4 正文与状态

- `POST /articles/batch`（最多 50）补正文；按 `content_version`/ETag 判断是否更新。
- `PATCH /articles/{id}/state`：`mutation_id` + `Idempotency-Key`；服务端按到达顺序。
- `POST /articles/state:batch`（最多 200）。
- `POST /articles/mark-all-read` -> 202 Job；轮询 `/jobs/{id}`。

### 3.5 图片

- 文章 HTML 只含 `/api/v1/assets/{id}`；必须带 Bearer 请求。
- 响应 `ETag` + `Cache-Control: immutable`；304 复用本地文件。
- 私有源资源按用户可见性校验；不能把签名/URL 当永久缓存键。
- 客户端按 `asset_id` 落盘，LRU + 收藏/当前文件夹 pin。

### 3.6 全文

- `POST /articles/{id}/fulltext` -> 202 Job。
- 轮询 `/jobs/{id}`；成功后重新 `GET /articles/{id}`，`fulltext_status=available`，`content_version` 递增。
- 失败时服务端保留 Feed 原文；客户端必须回退原文，不显示空白。
- 全文请求是用户显式动作；移动端不要自动批量触发。

### 3.7 搜索

- `GET /articles?q=<text>&limit=...&cursor=...`。
- 服务端 SQLite FTS5 trigram：标题 + 正文；中文按子串匹配。
- 少于 3 个字符走标题/作者/URL LIKE。
- 搜索结果仍按用户可见性过滤；客户端不要本地全量重建索引。

### 3.8 WebSub

- Android **不实现 hub 订阅**；这是服务端职责。
- `GET /subscriptions` 的 `websub_status`：
  - `active`：实时推送；
  - `pending`：已向 hub 订阅、等待 challenge；
  - `failed` / `expired`：退回轮询。
- 客户端只展示状态，不能假设推送一定到达；仍按 `sync/changes` 收敛。

### 3.9 能力协商

`GET /api/v1/meta`：

```json
{
  "features": {"long_poll": true, "sync_bootstrap": true, "assets": true,
               "opml": true, "fulltext": true, "websub": true, "search": true},
  "limits": {"max_batch_state": 200, "max_article_batch": 50,
             "sync_changes_max": 1000, "long_poll_max_seconds": 25}
}
```

Android 启动先读 `meta`，据此隐藏不可用入口（例如未配置 WebSub 的实例不显示“实时”）。

## 4. 客户端本地模型（与 Web 对齐）

| 表 | 关键列 |
|---|---|
| `sync_state` | `server_seq`, `snapshot_id`, `snapshot_seq`, `oldest_retained_seq` |
| `subscriptions` | 订阅镜像 + `websub_status` |
| `articles` | 元数据 + `content_version` + `content_state` |
| `article_states` | `is_read`, `is_starred`, `pending_read`, `pending_starred` |
| `outbox` | `mutation_id`, `article_id`, `patch`, `attempts`, `next_attempt_at` |
| `assets` | `asset_id`, ETag, 本地路径, pin, 配额 |

## 5. 阻塞项与下一步

Phase 3 开工前必须补齐：

1. JDK + Android SDK + Build Tools + 许可证。
2. Gradle wrapper 与 Maven 镜像（避免首次构建超时）。
3. 模拟器/真机或至少 Robolectric/Compose UI 测试环境。
4. APK 签名与发布渠道；隐私/权限清单。
5. 用 OpenAPI 生成 Kotlin 模型与契约测试（不手写重复 DTO）。
6. 复用 `web/outbox.test.mjs` 的同步向量，增加 Kotlin 回放测试。

在此之前，Android 只作为 API 消费方存在，不在本仓库新增 Android 代码。
