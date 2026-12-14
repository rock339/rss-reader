# Phase 2：全文、WebSub、FTS5 搜索与 Web 接线

> 状态：已实现并通过验收。Android 只完成环境评估，不新增原生工程。  
> 约束：性能门槛、Go 测试/vet/lint、Web `--ds-*` 规范继续有效；不提交、不推送。

## 1. 全文抓取

### 1.1 流程

1. Web/API 调 `POST /api/v1/articles/{id}/fulltext`，返回 `202 + Job`。
2. 后台用同一套 SSRF/超时/大小限制抓取文章页（最多 10 MiB）。
3. `go-readability` 抽取标题、正文 HTML、纯文本。
4. `bluemonday` 清洗；`Store.SetFulltext` 重写图片为 `/api/v1/assets/{id}`，写 `article_bodies(source='fulltext')`，`content_version+1`，更新 FTS。
5. Job 完成；客户端轮询 `/jobs/{id}`，再 `GET /articles/{id}`。
6. 任意一步失败：不写正文，保留 Feed 原文；Job `failed`，客户端显示“已保留原文”。

### 1.2 一致性

- `articles.content_hash` 仍是 Feed 去重哈希；详情 ETag 改为 `content_hash:content_version`，全文更新后 ETag 变化，304 正确失效。
- 全文 body 的图片引用仍走图片代理；离线/缓存规则不变。
- 重复请求会重新抽取，`content_version` 递增；不做无意义覆盖。

### 1.3 测试

- `TestFulltextJob`：mock 文章页 -> readability -> 图片重写 -> `fulltext_status=available` -> 脚本被清洗。
- `TestFulltextFailureKeepsFeedBody`：文章页 404 -> Job failed -> 原文仍可读。
- `BenchmarkReadabilityExtract`：约 **0.68 ms/op，272 KB/op，1242 allocs/op**（本机，20 段 HTML）。

## 2. WebSub

### 2.1 订阅

- 抓取成功后从 Feed body / HTTP `Link` 发现 `rel="hub"` 与 `rel="self"`，写回 `feed_sources.hub_url/self_url`。
- `ensureWebSub`：
  - 没有 `RSS_BASE_URL` 或没有 hub -> 跳过（WebSub 关闭）；
  - 已 active 且 lease 还剩 >10 分钟 -> 不重复订阅；
  - 否则生成 secret，Upsert 订阅行，关联该源的所有订阅用户，向 hub POST：
    - `hub.mode=subscribe`
    - `hub.topic`
    - `hub.callback=<base>/api/v1/websub/callback`
    - `hub.verify=async`
    - `hub.secret`
    - `hub.lease_seconds=86400`

### 2.2 回调校验

- `GET /api/v1/websub/callback`：
  - 校验 `hub.topic` 存在；
  - 返回 `hub.challenge`，更新 `lease_expires_at`、status=active；
  - `unsubscribe` 标记 expired。
- `POST /api/v1/websub/callback`：
  - 从 body `self` / `Link` 头取 topic；
  - 校验 `X-Hub-Signature` / `X-Hub-Signature-256`（sha1/sha256 HMAC）；
  - 记录 delivery（payload hash 去重）；
  - `feed.Parse` 走与轮询相同的 GUID/清洗规则，`UpsertArticles`，刷新统计，通知长轮询；
  - 重复 payload 返回 204 不重复入库；签名错误 403。

### 2.3 超时重订阅

- `webSubLoop` 每 10 分钟检查 `lease_expires_at < now+10m` 的 active/pending/failed 订阅；
- 重新 POST subscribe；失败标记 `failed`；
- 轮询调度始终保留：WebSub 失败不会让源停止更新。

### 2.4 状态与 Web

- `GET /subscriptions` 增加 `websub_status`：`active` / `pending` / `failed` / `expired`。
- Web 订阅列表显示“实时”“待验证”；没有 hub 的源不显示。
- `/meta.features.websub` 仅在配置 `RSS_BASE_URL` 时为 true。

### 2.5 测试

`TestWebSubSubscribeVerifyAndPush`：

1. Feed 含 hub/self -> 抓取后 hub 收到 subscribe 表单；
2. 模拟 hub GET challenge -> 200 + status active；
3. 带 HMAC 的 push -> 204，新文章入库；
4. 重复 push -> 204，文章数不变；
5. lease 置 0 -> `renewWebSub` 再次 POST hub。

## 3. FTS5 全文搜索

### 3.1 索引

```sql
CREATE VIRTUAL TABLE article_fts USING fts5(
  article_id UNINDEXED, title, body, tokenize='trigram'
);
```

- `trigram` 支持中文/子串匹配；`article_id` 不参与索引。
- 文章 upsert（Feed）与全文更新后 `DELETE + INSERT` 同步。
- 迁移 v3 创建表并从 `articles + article_bodies` 回填。
- `CleanupChanges` 周期执行 `INSERT INTO article_fts(article_fts) VALUES('optimize')`。

### 3.2 查询

- `GET /articles?q=...`：
  - `q` ≥ 3 字符 -> `article_fts MATCH "<quoted>"`；
  - 少于 3 字符 -> 标题/作者/URL LIKE；
  - 结果仍按用户订阅/收藏可见性过滤。
- Web 搜索框 300ms 防抖；≥3 字符走服务端，短词本地标题过滤。

### 3.3 测试与数字

- `TestFulltextSearch`：英文、中文、标题、短词、无结果。
- `TestAPILatency100k` 增加 `q=Article 50000`：**p50 0.60 ms / p95 0.67 ms**（50 次，10 万篇）。

## 4. Web 接线

- 文章详情：`抓取全文` 按钮 -> 202 Job -> 轮询 -> `已使用全文`；失败 toast 且原文保留。
- 搜索框：标题/正文；服务端 FTS。
- 订阅列表：`实时` / `待验证` 徽标（`websub_status`）。
- 所有新增 UI 使用 `--ds-*`；按钮 44px 命中区；无渐变/玻璃/3D。

## 5. 验收与实测

```sh
./scripts/test.sh
./scripts/perf.sh
cd web && npm test
```

| 指标 | 预算 | 实测 |
|---|---|---|
| API 列表 p95（10 万篇） | ≤ 200 ms | **85.4 ms**（p50 70.1 ms） |
| API 搜索 p95（10 万篇） | ≤ 200 ms | **0.67 ms** |
| 进程 RSS | ≤ 256 MiB | **28 MiB** |
| 抓取入库（100 篇） | ≥ 50 篇/秒 | **2793 篇/秒** |
| Readability | 记录趋势 | **0.68 ms/op，272 KB/op** |
| 100k 内存门槛 | ≤ 256 MiB | heap_alloc 0 / heap_sys 7 MiB |
| Web outbox 单测 | 全绿 | 8/8 |
| Go 测试 / vet / lint | 全绿 | 通过 / 0 issue |

## 6. 已知取舍

- WebSub secret 在 Phase 2 中按明文使用；Phase 3 已改为 AES-256-GCM（见 PHASE3.md）。
- WebSub 只支持一个 hub/topic；多 hub 与重试队列未做。
- 全文抓取按文章 URL 现抓现抽，不保存原始页面；失败只回退 Feed 原文。
- FTS 使用 trigram，索引体积大于 unicode61；换来中文子串可用。
- 搜索按短语匹配；复杂布尔语法不开放给用户，避免 FTS 注入与误用。
- Android 环境不可用，详见 [ANDROID-ENV.md](ANDROID-ENV.md)。
