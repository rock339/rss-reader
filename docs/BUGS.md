# Bug 排查与修复记录

> 原则：每个修复都要有可复现的失败模式与对应测试；不靠“看起来没问题”收口。

## 已修复

### B01 图片重写静默失效

- **现象**：文章正文含 `<img src="/img.png">`，但 `has_assets=false`，文章 HTML 没有 `/api/v1/assets/`。
- **根因**：`html.ParseFragment` 传入的 context node 缺少 `DataAtom`，解析失败；错误被吞掉后返回原始 HTML。
- **修复**：改为 `html.Parse("<body>...</body>")` + 查找 body，再遍历子树；不再静默返回原文。
- **测试**：`TestImageRewrite`；Web E2E 验证图片请求走 `/api/v1/assets/{id}`。

### B02 同步重置边界被绕过

- **现象**：把 `oldest_retained_seq` 调大模拟清理后，旧 `since_seq` 仍被接受，客户端会漏掉墓碑。
- **根因**：`SyncStatus` 把 `oldest` 钳制到 `current+1`，把“保留窗口起点”改小了。
- **修复**：删除钳制；`since_seq < oldest_retained_seq - 1` 必须返回 `410 sync_reset_required`。
- **测试**：`TestSyncCursorBoundaries`。

### B03 首次状态版本从 2 开始

- **现象**：第一次把文章标已读，返回 `version=2`，客户端以为发生过一次历史修改。
- **根因**：无状态行时用默认 `version=1` 再 `+1`。
- **修复**：无状态行时插入 `version=1`；已有行才递增。
- **测试**：`TestArticleDedupeAndState`。

### B04 304 响应丢失 ETag

- **现象**：Feed 返回 304 且不带 ETag 时，源记录的 ETag 被清空，下次退化为全量抓取。
- **根因**：`UpdateSourceAfterFetch` 直接用响应头覆盖，304 响应头可能为空。
- **修复**：空值时保留旧 ETag/Last-Modified。
- **测试**：`TestConditionalFetchPreservesETag`。

### B05 长轮询不会被写操作唤醒

- **现象**：`/sync/changes?wait=25` 在新建文件夹后仍睡到超时。
- **根因**：写接口只写 `sync_changes`，没有调用进程内通知器。
- **修复**：文件夹、订阅、状态、批量状态、导入、任务完成后调用 `Notifier.Notify`。
- **测试**：`TestLongPollWakesOnChange`（100 ms 内返回 folder 变更）。

### B06 任务可被跨用户读取

- **现象**：`GET /jobs/{id}` 只按 ID 查询，任何人猜到 UUID 都能读任务结果。
- **根因**：`jobs` 表没有 `user_id`，`GetJob` 忽略传入用户。
- **修复**：`jobs.user_id` + 外键；`CreateJob(userID,...)`；`GetJob` 按 `(id,user_id)` 查询。
- **测试**：编译期覆盖；建议 Phase 1 补跨租户测试。

### B07 文章资源列表缺少可见性校验

- **现象**：只要知道 article_id，就能列出其媒体，即使文章不属于当前用户。
- **根因**：`ArticleAssets` 直接用 article_id 查询 `article_media`，`userID` 参数未使用。
- **修复**：先调用 `articleSummaryByID(userID, articleID)` 做订阅/收藏可见性校验。
- **测试**：`TestImageRewrite`；建议 Phase 1 增加第二个用户。

### B08 `ids` 查询参数未实现

- **现象**：OpenAPI 声明 `GET /articles?ids=...`，服务端忽略该参数，返回全量第一页。
- **根因**：handler 没有解析 `ids`，`ArticleFilter` 也没有字段。
- **修复**：解析逗号分隔、最多 50 个；SQL `a.id IN (...)`；补 API 断言。
- **测试**：`TestAPISingleUserFlow` 中的 `ids` 断言。

### B09 退避 cap 被 jitter 突破

- **现象**：`backoff(100,0)` 可能超过 24 小时。
- **根因**：先 cap 再叠加 0–33% 抖动。
- **修复**：叠加抖动后再次 cap 到 24h。
- **测试**：`TestBackoffGrowsAndCaps`。

### B10 同步时间带本地时区

- **现象**：`/sync/status` 的 `server_time` 返回 `+08:00`，而其他接口是 UTC。
- **根因**：`s.now()` 未 `.UTC()`。
- **修复**：SyncStatus/Changes/Bootstrap 统一 UTC。
- **测试**：`TestSyncStatusUTC`。

### B11 每篇文章重建 HTML 清洗策略（性能 bug）

- **现象**：1000 篇解析 311 ms、254 MB 分配。
- **根因**：`SanitizeHTML` 每篇 `bluemonday.UGCPolicy()`，策略构建成本远大于清洗本身。
- **修复**：包级只读策略复用。
- **效果**：23.9 ms、29.5 MB，13× 更快。
- **测试/基准**：`BenchmarkParse1000Items`、`TestSanitizeHTML`。

### B12 逐篇事务拖慢抓取（性能 bug）

- **现象**：入库 374 篇/秒，抓取 100 篇需要 133 ms 以上。
- **根因**：每篇一次 `BEGIN/COMMIT`。
- **修复**：`UpsertArticles` 单事务批量；调度器改走批量。
- **效果**：3822 篇/秒，10.2×。
- **测试/基准**：`TestFetchThroughput100`、ingest benchmarks。

### B13 GUID 降级后仍可能重复

- **现象**：政策降级后，如果两个条目的 link+published 仍相同，GUID 会重复。
- **根因**：只重算一次，没有最终去重。
- **修复**：所有条目最终过一遍 `seen`，重复时用 `sha1(guid + url + title + content + index)` 兜底。
- **测试**：`TestBuildItemsFallsBackAndDegrades`。

### B14 硬编码默认密码无提示

- **现象**：直接启动会使用 `admin12345`，容易误暴露。
- **修复**：启动日志 WARN；README 明确生产必须覆盖；后续可改为首次启动随机密码/强制改密。
- **测试**：人工启动日志检查。

### B15 `jobs.result` 列缺失导致任务查询 500

- **现象**：`GET /jobs/{id}` 报 `SQL logic error: no such column: result`。
- **根因**：`FinishJob` 更新 `result`，但 schema 只有 `payload`；Phase 0 没有任务查询测试，未暴露。
- **修复**：`jobs` 增 `result TEXT`；`GetJob` 按 `(id,user_id)` 查询。
- **测试**：`TestMultiUserIsolation` 中 A 的 job 200、B 的 job 404。

### B16 assets 缺少鉴权与租户可见性

- **现象**：只要知道 asset_id 就能读取他人文章图片。
- **根因**：`/assets` 走 optionalAuth，`AssetForServe` 只按 asset_id 查询。
- **修复**：改为必须登录；`AssetForServe(userID,id)` 要求至少一篇引用文章对当前用户可见。
- **测试**：`TestMultiUserIsolation` 覆盖 B 访问 A 的 asset -> 404，A -> 200。

### B17 旧 Phase 0 数据库缺少新列

- **现象**：升级后 `jobs.result`/`media_assets.updated_at` 等列不存在，启动或查询失败。
- **根因**：schema 只在首次创建时执行，没有版本迁移。
- **修复**：`schema_migrations` 升到 v2；`migrateV2` 用 `PRAGMA table_info` + `ALTER TABLE` 补齐列。
- **测试**：新库 `go test ./...`；迁移路径由 `columnExists` 保护，建议后续补旧库 fixture。

### B18 长轮询通知只能唤醒一个等待者

- **现象**：两个长轮询并发时，一次变更只唤醒其中一个，另一个等到超时。
- **根因**：`Notifier` 用单容量 channel 发送一个信号。
- **修复**：`Notify` 删除并按用户关闭 channel，广播所有等待者；每用户最多 2 个等待者，超限 429。
- **测试**：`TestLongPollWakesOnChange`；并发上限为代码路径。

### B19 全文页 Content-Type 为 octet-stream 时被拒绝

- **现象**：静态站点/无扩展名页面返回 `application/octet-stream`，readability 明明可解析却 Job failed。
- **根因**：`FetchPage` 只接受 `text/html`/`xhtml`。
- **修复**：允许 `application/octet-stream`，仍受 10 MiB 与 SSRF 限制。
- **测试**：`TestFulltextJob` 使用 mock 页面。

### B20 全文更新后 ETag 未失效

- **现象**：抓取全文后 `content_version` 变了，但详情 ETag 仍来自 Feed `content_hash`，客户端可能 304 拿到旧缓存。
- **修复**：详情 ETag 改为 `content_hash:content_version`。
- **测试**：`TestFulltextJob` + 现有 304 测试。

### B21 WebSub 重复投递记录两次

- **现象**：同一 push 先记 accepted，又插一条 duplicate。
- **根因**：第一次 `RecordWebSubDelivery` 的 duplicate 返回值被忽略，随后又调用一次。
- **修复**：只记录一次，duplicate 直接 204。
- **测试**：`TestWebSubSubscribeVerifyAndPush` 的重复 push 断言文章数不变。

### B22 FTS5 迁移未回填旧文章

- **现象**：旧库升级 v3 后，历史文章搜不到。
- **修复**：`migrateV3` 从 `articles + article_bodies` 回填 `article_fts`。
- **测试**：新库 `TestFulltextSearch`；旧库回填路径由迁移代码覆盖。

### B23 WebSub secret 明文落库

- **现象**：`secret_ciphertext` 实际存明文 secret；数据库泄露即等于 hub secret 泄露。
- **修复**：AES-256-GCM `v1:` 封装；密钥来自 `RSS_SECRET_KEY`/文件，启动校验 32 字节；加解密失败标记订阅 failed。
- **测试**：`TestSecretBoxRoundTripAndTamper`、`TestLoadSecretKey`、`TestWebSubRequiresKey`。

### B24 GReader `edit-tag` 的 `T` 表单 token 未被认证

- **现象**：GReader 客户端常把 token 放 form `T`，原 auth 中间件只认 Bearer/cookie，直接 401。
- **修复**：`edit-tag` 认证支持 `T`；`Authorization: GoogleLogin auth=` 也支持。
- **测试**：`TestGReaderMinimalSubset` 使用 `T` 完成 edit-tag。

## 已知限制（未伪装成已修复）

| 限制 | 影响 | 计划 |
|---|---|---|
| 媒体按 URL 占位 hash，不是字节级内容寻址 | 同一图片不同 URL 会重复存储 | Phase 1 下载后计算 SHA-256，合并引用 |
| bootstrap 未按 per_feed 截断 | 大账号快照较大 | 后续加 cap |
| Web outbox 用 localStorage | 队列很大时受 5 MiB 限制 | 迁移 IndexedDB |
| WebSub secret 明文存 `secret_ciphertext` | 数据库泄露即泄露 secret | KMS/AES-GCM |
| FTS trigram 索引体积偏大 | 磁盘占用增加 | 评估 unicode61/分片 |
| 全文抓取覆盖 Feed 标题 | 列表标题可能变化 | 保留原标题或可配置 |
| 无 `go test -race` | 本环境缺 gcc/CGO | CI 提供 gcc 后加入 |
| 无全文/WebSub/GReader | Phase 2/3 | 按报告路线 |
| 单实例 SQLite | 多实例会分裂 | 切 PostgreSQL + 共享媒体 |

## 复现与回归

```sh
go test ./... -short
go test ./... -run 'TestImageRewrite|TestSyncCursorBoundaries|TestConditionalFetchPreservesETag|TestLongPollWakesOnChange|TestArticleCursorPagination'
golangci-lint run
```
