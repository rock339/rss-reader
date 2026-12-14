# 移动端客户端（Android / iOS）

离线优先的 RSS 阅读器原生客户端，共用服务端 `/api/v1` HTTP 契约。两端都实现了：设备令牌登录、订阅列表、文章列表与详情、已读/收藏（带 outbox）、本地正文与图片缓存、bootstrap + 增量同步（游标/墓碑）、全文抓取。

## 契约来源

> 仓库 `main`（v0.1.0）**没有** `spec/openapi.yaml`，也没有 `spec/` 目录（`git ls-tree -r main` 已确认）。因此客户端契约以以下真实来源为准，逐字段对齐：
>
> - `internal/server/server.go`：路由、鉴权中间件、错误包 `application/problem+json`
> - `internal/server/handlers.go`：登录/令牌、订阅、文章、状态、bootstrap/changes/status、jobs
> - `internal/server/ratelimit.go`：429 `rate_limited`、`Retry-After`、`X-RateLimit-*`
> - `internal/store/sync.go` 与 `internal/store/articles.go`：`Change`/`Bootstrap`/`ArticleSummary` 等响应结构
> - 根 `README.md` 的 API 表与限额、`internal/server/*_test.go` 的实测行为
>
> 若后续补 OpenAPI，应以上述实现为准生成，而不是反过来改服务端。

关键字段约定（两端 DTO 均按此实现）：

| 场景 | 请求 | 关键响应 |
|---|---|---|
| 设备令牌 | `POST /auth/tokens` `{email,password,name}` | `{token,token_id,expires_at}`，后续 `Authorization: Bearer` |
| 订阅 | `GET/POST /subscriptions` | `items[]`，含 `unread_count`、`websub_status` |
| 文章列表 | `GET /articles?state&subscription_id&folder_id&q&ids&cursor&limit` | `{items,next_cursor,has_more,server_seq}` |
| 文章详情 | `GET /articles/{id}`，可带 `If-None-Match` | `content_html`/`content_etag`/`fulltext_status`；304 复用缓存 |
| 已读/收藏 | `PATCH /articles/{id}/state`，`Idempotency-Key` | `{article_id,is_read,is_starred,version,seq}` |
| 首次同步 | `GET /sync/bootstrap[?snapshot_id&cursor]` | `{snapshot_id,seq,folders,subscriptions,articles,next_cursor}` |
| 增量同步 | `GET /sync/changes?since_seq&limit&wait` | `{since_seq,next_seq,has_more,changes[]}`，`X-Sync-Seq` |
| 游标异常 | — | `409 cursor_ahead`；`410 sync_reset_required`（meta 带 `oldest_retained_seq`） |
| 同步重置 | — | 清空游标并重新 bootstrap（两端都自动处理） |
| 全文 | `POST /articles/{id}/fulltext` | `202` + job，`GET /jobs/{id}` 轮询 |
| 图片 | `GET /assets/{id}` | 需 Bearer；≤10 MiB；`ETag`/304 |

## 目录

```text
clients/
├── android/                 Kotlin + Jetpack Compose（Material 3 + 手写 --ds-* tokens）
│   ├── app/src/main/java/com/rssreader/mobile/
│   │   ├── data/            ApiClient、DTO、SessionStore、Outbox、SyncEngine、SyncRepository、图片缓存
│   │   ├── data/db/         Room：articles/bodies/subscriptions/folders/pending_ops/sync_meta/staging
│   │   └── ui/              Login、列表、详情、订阅、主题 tokens、ViewModel
│   ├── app/src/test/        JVM 单测：Outbox 9、SyncEngine 8、AccountApi 7（MockWebServer）
│   └── app/src/androidTest/ Compose UI 测试：登录 3 例、列表 4 例
└── ios/                     SwiftUI + URLSession + Keychain
    ├── RssReader.xcodeproj  Xcode 16 工程（objectVersion 77，同步文件夹分组）+ 共享 scheme
    ├── Config/Info.plist    ATS 仅放行本地网络
    ├── RssReader/           App/Models/Networking/Security/Persistence/Sync/ViewModels/Views/Support
    └── RssReaderTests/      XCTest：Outbox、SyncEngine、APIClient（URLProtocol stub）
```

## Android

技术栈：Kotlin 2.0.21、AGP 8.5.2、Gradle 8.9（wrapper）、compileSdk/targetSdk 35、minSdk 26、Compose BOM 2024.09.03、Room 2.6.1（KSP）、OkHttp 4.12、kotlinx.serialization、EncryptedSharedPreferences。

### 构建（本环境已实测）

```sh
# JDK 17（Temurin）
curl -fsSL -o jdk17.tar.gz "https://api.adoptium.net/v3/binary/latest/17/ga/linux/x64/jdk/hotspot/normal/eclipse"
sudo mkdir -p /opt/jdk17 && sudo tar -xzf jdk17.tar.gz -C /opt/jdk17 --strip-components=1

# Gradle 8.9（也可直接用仓库 wrapper）
curl -fsSL -o gradle.zip https://services.gradle.org/distributions/gradle-8.9-bin.zip
sudo unzip -q gradle.zip -d /opt/gradle

# Android SDK（cmdline-tools + platform 35 + build-tools 35）
curl -fsSL -o cmdline-tools.zip https://dl.google.com/android/repository/commandlinetools-linux-13114758_latest.zip
sudo mkdir -p /opt/android-sdk/cmdline-tools && unzip -q cmdline-tools.zip -d /tmp/ct
sudo mv /tmp/ct/cmdline-tools /opt/android-sdk/cmdline-tools/latest
yes | /opt/android-sdk/cmdline-tools/latest/bin/sdkmanager --sdk_root=/opt/android-sdk --licenses
/opt/android-sdk/cmdline-tools/latest/bin/sdkmanager --sdk_root=/opt/android-sdk \
  "platform-tools" "platforms;android-35" "build-tools;35.0.0"

cd clients/android
export JAVA_HOME=/opt/jdk17 ANDROID_HOME=/opt/android-sdk
echo "sdk.dir=$ANDROID_HOME" > local.properties     # 或只用环境变量，local.properties 已 gitignore
./gradlew --no-daemon testDebugUnitTest assembleDebug assembleDebugAndroidTest
```

环境特殊点（已写进调试记录，不在仓库里硬编码）：

- 本机 `maven.google.com` TLS 不通，`settings.gradle.kts` 显式使用 `https://dl.google.com/dl/android/maven2`。
- 沙箱网络需要 HTTP 代理，Gradle JVM 不读 `HTTP_PROXY`；本机写入了 `~/.gradle/gradle.properties` 的 `systemProp.http(s).proxyHost/Port`，**没有**提交到仓库。
- AGP 8.5.2 官方只测到 compileSdk 34，构建时出现提示但仍成功；后续可升级 AGP 8.7+。

### 实测结果

| 项 | 命令 | 结果 |
|---|---|---|
| Kotlin 编译 | `./gradlew compileDebugKotlin` | 通过 |
| Debug APK | `./gradlew assembleDebug` | **成功**，`app/build/outputs/apk/debug/app-debug.apk`（18 MB） |
| JVM 单测 | `./gradlew testDebugUnitTest` | **24/24 通过**（OutboxTest 9、SyncEngineTest 8、AccountApiTest 7） |
| Compose UI 测试编译 | `./gradlew assembleDebugAndroidTest` | **编译通过**，产物 `app-debug-androidTest.apk` |
| Compose UI 测试执行 | `./gradlew connectedDebugAndroidTest` | **未执行**：本机无 `/dev/kvm`，无法启动模拟器；需真机或带 KVM 的 CI |

### Android 实现要点

- **认证**：`SessionStore` 用 `EncryptedSharedPreferences`（MasterKey AES-256-GCM）保存 base URL、邮箱、设备令牌与 token id；令牌由 `POST /auth/tokens` 签发，可单独撤销。
- **账户状态兼容**：服务端用 401 `unauthorized` 表示会话/令牌失效、停用或删除；`AuthPolicy` 统一判定并清除本地凭据，403 只提示无权限、不清凭据。密码重置端点（自助申请/令牌重置）已接入客户端，`reset_token_invalid`(410) 与 `reset_token_used`(409) 有独立提示。
- **离线缓存**：Room 存文章元数据、正文、订阅、文件夹、outbox、同步游标。bootstrap 分页先写 `staging_articles`，最后一页在单事务内切换，避免半套快照。
- **增量同步**：`since_seq` 与变更在同一事务内推进；`article/delete` 墓碑删除本地行；`article_state` 在无本地待同步操作时采用服务端值；`bulk_article_state` 按 folder/subscription 批量置已读；`410` 自动重新 bootstrap。
- **outbox**：与服务端 `mutation_id` + `Idempotency-Key` 对齐；同文章未发送意图合并；400/404/410/422 与非幂等冲突（409 `idempotency_key_reused`）丢弃；网络/5xx 指数退避（1s→300s 封顶）并停止，保证顺序；401 停止并提示重新登录，不清本地文章。
- **正文与图片**：打开文章时按 `content_etag` 条件请求，304 复用缓存；正文落 Room；图片走 `/api/v1/assets/{id}`（带 Bearer），落 `filesDir/images/<sha256>`，正文渲染用 `TextView + HtmlCompat` 的 `ImageGetter` 从本地缓存取图，命中失败才异步补拉。
- **首屏预热**：登录/同步后 `prefetchBodies(15)` 顺序缓存最新正文，飞行模式可读。
- **UI 规范**：`ui/theme/DsTokens.kt` 逐项映射 `--ds-*`（深色 `#121418/#1B1E24/#252931`、文字 `#E6E8EC/#AEB4BE`、强调 `#3A9AFF`、间距 4/8/12/16/24/32/40/48、圆角 4/8/12/16、字号 12/14/16/20/32、命中区 ≥44dp）；无渐变、无玻璃拟态、无 3D、无组件内硬编码色值。
- **明文流量**：`network_security_config.xml` 仅放行 `10.0.2.2`/`127.0.0.1`/`localhost`，其余强制 HTTPS。

## iOS

技术栈：SwiftUI、URLSession async/await、Keychain（`SecItem*`）、文件型离线缓存（原子写），iOS 17+。

### 构建（未执行）

本环境是 Linux，无 Xcode/macOS，**未编译、未运行**。在 macOS 上：

```sh
cd clients/ios
xcodebuild -project RssReader.xcodeproj -scheme RssReader \
  -destination 'platform=iOS Simulator,name=iPhone 15' build
xcodebuild -project RssReader.xcodeproj -scheme RssReader \
  -destination 'platform=iOS Simulator,name=iPhone 15' test
```

工程为 Xcode 16 格式（`objectVersion = 77`，`PBXFileSystemSynchronizedRootGroup` 同步 `RssReader/`、`RssReaderTests/` 目录），新增 Swift 文件不需要改 pbxproj。`Config/Info.plist` 打开 `NSAllowsLocalNetworking` 以便连本机服务端，其余仍走 ATS。

本环境完成的检查：Swift 6.0.3 Linux 工具链的 `swiftc -parse` 对 **21/21** 个 Swift 源文件语法通过；`-parse` 只做语法解析，**不做类型检查**（SwiftUI/WebKit/UIKit/Security 模块在 Linux 不可用），因此 Xcode 下仍可能出现类型错误。

### iOS 实现要点

- **认证**：`KeychainTokenStore` 以 generic password 存 `Session{baseURL,email,token,tokenId}`，`kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly`；登录后所有请求带 Bearer。
- **离线缓存**：`OfflineStore` actor 用 `snapshot.json`（文章/订阅/文件夹/`sinceSeq`）+ `bodies/<id>.json` + `images/<sha256>.img`，写入均 `.atomic`；bootstrap 先在内存分页收集，最后一页 `replace(with:preservingPending:)` 一次性替换并保留待同步标记。
- **增量同步**：`SyncService.pullChanges` 处理 `article` 墓碑、`article_state`、`bulk_article_state`、订阅/文件夹增删；`410` 自动 bootstrap；游标与变更一起落盘。
- **outbox**：`Outbox` 与 Kotlin/Web 版本同规则（合并、顺序、退避、终态丢弃、401 停止），`SyncService.flushOutbox` 用 `mutation_id` 作 `Idempotency-Key`。
- **正文与图片**：`articleIfChanged` 支持 304；正文写 `bodies/`；渲染前 `renderHTML` 把 `/api/v1/assets/*` 图片预取并内联为 `data:` URI，再交给 WKWebView，因此断网也能显示图片。
- **UI 规范**：`Support/DesignTokens.swift` 与 Android 同源映射 `--ds-*`；`ArticleWebView` 注入的样式表也引用 token 十六进制值，无渐变/玻璃拟态/3D。

## 测试矩阵

| 层 | 用例 | 状态 |
|---|---|---|
| 后端 API（httptest） | 认证失败 6 例、限流 429、同步游标/墓碑/重置、跨用户隔离 | **执行通过**（见根 README 汇总） |
| Web 组件（Vitest + @vue/test-utils + jsdom） | 登录成功/失败、订阅新增、打开即已读、搜索、离线 outbox 补传 | **6/6 通过** |
| Web outbox（Node test） | 队列合并/退避/重放 | 8/8 通过 |
| Android JVM | Outbox 9、SyncEngine 8、账户兼容 7 | **24/24 通过** |
| Android Compose UI | 登录 3、列表/收藏/离线空态 4 | **编译通过，未执行**（无 KVM/模拟器） |
| iOS XCTest | Outbox 9、SyncEngine 7、APIClient 6、账户兼容 6 | **未执行**（无 Xcode）；`swiftc -parse` 23 文件通过 |

## 已知缺口

1. iOS 未编译：工程结构、类型错误、UI 布局、Keychain 真机行为都需要在 macOS/Xcode 验证。
2. Android 仪器测试未执行：需真机或 KVM；Compose 断言目前覆盖登录与列表，详情页与同步流程靠 JVM 单测覆盖。
3. 后台同步：两端都只做前台同步；Android 的 WorkManager 周期同步、iOS 的 BGAppRefreshTask 未实现。
4. 长轮询：两端暂用普通增量拉取（`wait=0`），服务端 `wait` 与 `too_many_waiters` 未在客户端验证。
5. 多账号切换：单账号模型，未做本地多用户隔离。
6. 图片缓存配额：Android 100 MiB LRU 式删除、iOS 未设上限，均无磁盘压力测试。
