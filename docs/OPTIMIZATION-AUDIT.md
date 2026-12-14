# 优化前勘察清单（未改代码、未提交）

> 基线版本：`VERSION 0.1.0`，分支 `trae/agent-a26341f7d2cb076d`，工作区干净（`git status` 无输出）。
> 环境：4–5 vCPU Intel Xeon 8582C / 10 GB / Linux / Go 1.26.0 / Node 22.23 / SQLite（modernc 1.64，纯 Go）。
> 方法：所有性能数字为本机实测（`go test -bench`、`go tool pprof`、`httptest`、`EXPLAIN QUERY PLAN`）；
> 不可测项单独标注「未测」并给出可直接执行的命令。所有实验在仓库副本 `/tmp/rssbench` 中进行，工作区零改动。

---

## 0. 先决结论（按投入产出排序）

| 优先级 | 条目 | 证据 | 收益 |
|---|---|---|---|
| P0-1 | 列表查询缺一条全局排序索引 | `EXPLAIN QUERY PLAN` 显示 `SCAN a` + `USE TEMP B-TREE FOR ORDER BY`；补索引后同一 `TestAPILatency100k` p50 88.3 ms → **0.699 ms** | p50 快 **126×**，p95 快 **101×**，入库仅慢 2.8% |
| P0-2 | 无日期文章 `published_at` 存成 -62135596800 | 实测入库后 `published_at=-62135596800`，`NULLIF(x,0)` 恒不命中 | 排序/日期过滤/前端时间显示全错 |
| P0-3 | 同一篇文章出现两个相同 `<img src>` 会让整批入库失败 | 实测 `UNIQUE constraint failed: article_media...`，`articles persisted=0` | 单个坏图 → 整个 Feed 抓取失败 → 20 次后退订 |
| P0-4 | 干净检出无法编译/跑测试 | `go build ./...` → `internal/server/static.go:11:12: pattern dist: no matching files found` | 新人/CI 第一道门就红 |
| P1-1 | `feed.Parse` 之后 `Fetch` 又跑了一遍 `DiscoverLinks` | 实测多出 11.2 ms/1000 篇，占解析时间 29% | 解析 CPU −29% |
| P1-2 | 批量接口逐个开事务（200 条 = 200 个事务） | 实测 `handleBatchState` 200 条 357 ms | 可降到 ~20 ms 量级 |
| P1-3 | 同步变更页 N+1（500 条 = 500 次点查） | 实测 27.7 ms / 38.5k allocs | 一轮 SQL 化 |

---

## 1. 代码构成清单

### 1.1 总量

| 层 | 生产代码 | 测试代码 | 合计 |
|---|---:|---:|---:|
| Go（`internal` + `cmd`） | **7,800** | 3,720 | 11,520 |
| Web（`web/src` + 配置） | 3,303 | （含在左列） | 3,303 |
| Android（Kotlin） | 2,976 | 399 | 3,375 |
| iOS（Swift） | 2,396 | 576 | 2,972 |
| 文档（`docs` + 根 README 等） | — | — | 2,688 |
| 脚本 / 部署 | — | — | 364 |

Go 分包（生产/测试行数）：

| 包 | 生产 | 测试 | 说明 |
|---|---:|---:|---|
| `internal/store` | 3,603 | 675 | 最大包；SQL 全在这 |
| `internal/server` | 3,247 | 2,825 | 测试比接近 1:1，覆盖率 66.0% |
| `internal/feed` | 586 | 142 | 覆盖率 59.5% |
| `internal/migrate` | 195 | 78 | 覆盖率 64.6% |
| `cmd/rssd` | 119 | 0 | |
| `cmd/rss-import` | 50 | 0 | |

测试存量：Go 57 个 `Test*` + 6 个 `Benchmark*`；Web 25 个用例；Android 24 个 `@Test`；iOS 28 个 test 函数。
覆盖率：`store 44.8%`、`feed 59.5%`、`migrate 64.6%`、`server 66.0%`（`go test ./internal/... -short -cover`）。

### 1.2 跨端重复实现（同一逻辑写了 3 遍）

| # | 逻辑 | Web | Android | iOS | 行数合计 | 现状 |
|---|---|---|---|---|---|---|
| D1 | 离线发件箱（入队/合并/排序/退避/终止判定/重放） | `web/src/outbox.js`(128) | `data/Outbox.kt`(144) | `Sync/Outbox.swift`(143) | **415** | 三份算法同构，注释里互指「mirror」 |
| D2 | 鉴权失败判定与文案 | `App.vue:77-96` | `data/AuthPolicy.kt`(28) | `Security/AuthPolicy.swift`(29) | ~85 | Kotlin/Swift 逐行对译，连中文文案都一样 |
| D3 | 同步合并/冲突策略 | `App.vue:101-138` | `data/SyncEngine.kt`(158) | `Sync/SyncEngine.swift`(105) | ~400 | 冲突规则「本地未确认的变更优先」三处独立实现 |
| D4 | 同步调度与落地 | `App.vue:202-330` | `data/SyncRepository.kt`(308) | `Sync/SyncService.swift`(312) | ~760 | 含离线图片缓存策略，见 D5 已分叉 |
| D5 | 离线图片缓存 | `/api/v1/assets/{id}` | `data/ArticleImageCache.kt`(54)+`ArticleBody.kt:67-83` | `SyncService.renderHTML`（转 data: URI） | — | **已分叉**：Android 走文件缓存，iOS 走 data URI 内联 |
| D6 | 设计令牌 | `web/src/style.css:1-140` | `ui/theme/DsTokens.kt`(80) | `Support/DesignTokens.swift`(91) | ~310 | **已分叉**，见下 |
| D7 | API 数据模型 | 隐式（`App.vue` 直接用字段） | `data/Models.kt`(210) | `Models/APIModels.swift`(179) | 389 | 字段名靠约定 |
| D8 | 时间格式化 | `web/src/format.js:1-7` | `ui/ArticleListScreen.kt:40-41` | `Support/DateFormatting.swift` | 23 | **已分叉**：Web 出 `12/14 22:45`，Android/iOS 出 `12-14 22:45` |

**D6 令牌已分叉的具体证据（同一语义三个值）**

| 令牌 | Web（`style.css`） | Android（`DsTokens.kt`） | iOS（`DesignTokens.swift`） |
|---|---|---|---|
| `danger` | 浅色 `#b42318` / 深色 `#ff8a8a` | `#E5484D` | `#E5484D` |
| `on-accent` | `#121418` | `#06121E` | 未定义 |
| `accent-hover` | `#0877e6` / `#5babff` | 有 | **缺** |
| `warning` | `#8a5a00` / `#f5c518` | **缺** | **缺** |

→ 可执行改动：把「语义令牌 → 值」抽成一份被三端消费的源（如 `web/src/tokens.json` + 生成脚本），或至少在 CI 里加一条比对断言。预估统一后减少 ~120 行重复。

### 1.3 仓库内的重复实现（同一逻辑写了两遍）

| # | 位置 A | 位置 B | 说明 |
|---|---|---|---|
| D9 | `internal/feed/feed.go:147` | `internal/feed/feed.go:169` | `DiscoverLinks` 对同一份 body 解析两次（生产路径每次抓取都命中） |
| D10 | `internal/store/articles.go:437-447` | `internal/store/sync.go:228-236` | 两段近乎相同的 10 列 SELECT（列表 vs 单篇摘要），字段改动需改两处 |
| D11 | `internal/server/fetch.go:101-108` | `internal/server/websub.go:240-247` | `feed.Item → store.ArticleInput` 字段搬运各写一遍，逐字段 8 行 |
| D12 | `internal/server/server.go:204-213` | 同上 | GReader 五条路由注册两遍（`/reader/...` 与 `/api/v1/reader/...`），可改循环 |
| D13 | `internal/store/schema.sql:34-568` | `internal/store/store.go:139-278` | `migrateV2..V6` 把 `settings`/`audit_log`/`auth_audit`/`password_resets`/`article_fts` 的 DDL 又抄了一遍，约 **60 行** 重复 DDL，双向漂移风险 |
| D14 | `web/src/App.vue:402-407`（`fmt`） | `web/src/format.js:1-7`（`fmtDateTime`） | 完全相同的实现，App.vue 没 import 现成函数 |
| D15 | `internal/server/ratelimit.go:125-144` | 标准库 | 手写 `intString`/`strconvItoa`（20 行）等价于 `strconv.Itoa` |
| D16 | `internal/store/store.go:539-543` / `594-598` | 同上 | `UserBySessionToken` / `UserByAPIToken` 是对 `...AndSessionByToken` 的一行包装，仅 1 处调用 |

### 1.4 死代码

`deadcode -test ./...` 输出（含测试也无人调用）：

| # | 位置 | 行数 | 备注 |
|---|---|---|---|
| X1 | `internal/store/accounts.go:146` `Store.CountActiveAdmins` | 6 | 与 `UpdateUser`/`DeleteUser` 内联的 COUNT 重复 |
| X2 | `internal/store/accounts.go:552` `Store.RevokeAllTokens` | 11 | 无人调用 |
| X3 | `internal/store/store.go:70` `Store.Path` | 1 | |
| X4 | `internal/store/store.go:72` `Store.Now` | 1 | |
| X5 | `internal/store/store.go:594` `Store.UserByAPIToken` | 4 | |
| X6 | `internal/store/subscriptions.go:423` `Store.SetSourceNextPoll` | 4 | |
| X7 | `internal/store/websub.go:57` `Store.WebSubForSource` | 9 | |
| X8 | `internal/server/server.go:40` `Config.AllowedOrigins` | 1 | 声明了但全仓库 0 次读取，也没有任何 CORS 中间件 → 配置项是空承诺 |
| X9 | `internal/store/articles.go:271` `_ = images` | 1 | `ArticleInput.Images` 从未被调用方赋值，导致 `article_bodies.image_count` 恒为 0 |

死代码合计可直接删除 **≈36 行**（X1–X7），X8/X9 各 1 行 + 需要连带清理参数。

### 1.5 只为抽象而抽象的分层

| # | 位置 | 问题 | 建议 |
|---|---|---|---|
| A1 | `jobs` 表（`schema.sql:535-554`）+ `store/jobs.go`(109) | 表里有 `run_at/attempts/max_attempts/locked_until` 与 `jobs_due_idx`/`jobs_locked_idx`，暗示一个持久化队列；实际没有任何 worker 消费，任务都是 handler 里 `go func(){}` 原地跑。列与索引是纯装饰 | 要么实现 worker，要么把 `attempts/max_attempts/locked_until` 与两个索引删掉；保留 `id/status/result`（客户端确实在轮询 job） |
| A2 | `store.Store.DB()` 暴露原生 `*sql.DB` | 被 `perf_test.go`/`bench_test.go`/`seedAPIArticles` 用来绕开 store 层塞数据，等于承认缺少批量种子接口 | 只在测试里用即可，但会诱使生产代码绕过 store |
| A3 | `internal/server/static.go:11` `//go:embed dist` | 硬依赖先构建前端产物，仓库里没有 `dist` → 干净检出无法编译 | 见 B12 |
| A4 | `docs/` 9 份 Phase 文档 | `PHASE0/1/2/3 + DELIVERY + RELEASE-NOTES` 与 `CHANGELOG.md` 内容重叠 | 合并为一份「现状 + 计划」，预估减 ~300 行文档 |

### 1.6 「能删而不掉功能」的条目与预估

| 项 | 位置 | 预估删除 |
|---|---|---|
| X1–X7 七个未调用函数 | 见 1.4 | 36 行 |
| X8 `Config.AllowedOrigins` | `server.go:40` | 1 行 |
| D15 手写 itoa | `ratelimit.go:125-144` | 20 行 |
| D14 `App.vue` 的 `fmt` | `App.vue:402-407` | 6 行 |
| A1 `jobs` 未用列 + 2 个索引 | `schema.sql:544-545,554` | 3 列 + 2 行索引（需迁移） |
| A4 Phase 文档合并 | `docs/PHASE*.md` | ~300 行 |
| `store.go:362-364` `closeRows` 与散落的 `_ = rows.Close()` 二选一 | 多处 | ~5 行 |
| **合计（不含文档与需迁移项）** | | **≈68 行**；含文档 ≈368 行 |

> 说明：Go 生产代码只有 7,800 行，可删比例不高。真正的压缩空间在 1.2 的跨端重复（D1/D3/D4 合计 ~1,575 行三份实现）——但那是「收敛到一份协议 + 两端薄客户端」的结构性工作，不是本轮能顺手删的。

---

## 2. 性能基线

### 2.1 复现命令

```sh
# 列表延迟 / 搜索延迟 / RSS（10 万篇，门禁测试）
RUN_PERF=1 go test ./internal/server -run TestAPILatency100k -v -count=1
# 抓取+解析+入库吞吐（httptest，100 篇）
RUN_PERF=1 go test ./internal/server -run TestFetchThroughput100 -v -count=1
# 内存天花板（10 万篇）
RUN_PERF=1 go test ./internal/store -run TestMemoryCeiling100k -v -count=1
# feed 解析
go test ./internal/feed -run '^$' -bench 'BenchmarkParse1000Items|BenchmarkReadabilityExtract' -benchmem -benchtime=10x
# 入库批量 vs 逐篇
go test ./internal/store -run '^$' -bench 'BenchmarkIngestBatch50|BenchmarkIngestPerArticle50' -benchmem -benchtime=3x
```

> ⚠️ 现成 `Makefile` 的 `bench` 目标用 `-benchtime=5x`/`3x`，实测同一 benchmark 冷/热两次能差 3 倍
> （`BenchmarkParse1000Items` 24.3 ms vs 71.4 ms）。`docs/PERFORMANCE.md` 里的绝对值因此不可复现。
> 建议改成 `-benchtime=2s -count=5` 并报中位数（见 U12）。

### 2.2 实测数字

**抓取与解析（1000 篇/次）**

| 基准 | ns/op | B/op | allocs/op |
|---|---:|---:|---:|
| `BenchmarkParse1000Items`（gofeed+`buildItems`，仓库自带） | 24.3–28.0 ms | 29.46 MB | 156,181 |
| `Parse()` 生产路径（含一次 `DiscoverLinks`） | 33.6 ms | 31.87 MB | 222,022 |
| 同上但去掉 `DiscoverLinks`（隔离其成本） | 28.0 ms | 30.59 MB | 187,980 |
| `DiscoverLinks` ×2（单独跑） | 8.95 ms | 2.24 MB | 68,082 |
| `BenchmarkReadabilityExtract` | 0.63–0.75 ms | 268–277 KB | 1,238 |

**入库**

| 基准 | ns/op | 吞吐 |
|---|---:|---:|
| `BenchmarkIngestBatch50`（单事务 50 篇） | 25.6 ms | 1,955 篇/s |
| `BenchmarkIngestPerArticle50`（50 个事务） | 275.2 ms | 181.7 篇/s |
| `TestFetchThroughput100`（httptest 端到端） | 32.4 ms / 100 篇 | **3,089 篇/s** |

→ 批量入库比逐篇快 **10.7×**（这条已经优化过，`docs/PERFORMANCE.md` 有记录）。

**列表 / 同步 / 批量（关键路径，全部本机实测）**

| 操作 | 耗时 | 分配 | 备注 |
|---|---:|---:|---|
| `ListArticles` 10 万篇 limit=50 | **113.6 ms** | 71 KB / 1,296 allocs | 全表扫 + 临时 B 树排序 |
| `GET /api/v1/articles?limit=50` 10 万篇 | p50 **88.3 ms** / p95 **155.8 ms** | RSS 28 MiB | `TestAPILatency100k` |
| `GET /articles?q=` FTS 10 万篇 | p50 **0.87 ms** / p95 **4.24 ms** | — | 搜索路径本来是健康的 |
| `Changes(since=0, limit=500)` | **27.7 ms** | 1.58 MB / 38,558 allocs | N+1：500 次点查 |
| `handleBatchState` 200 条 | **357 ms** | 1.04 MB / 26,383 allocs | 200 个事务 |
| `RefreshSubscriptionStats`（20 订阅 / 2 万篇） | **67.3 ms** | 240 B / 7 allocs | 每次抓取按订阅者数量重复调用 |
| `GetArticlesByIDs` 50 篇 | **6.76 ms** | 342 KB / 8,601 allocs | N+1：50 次 `GetArticle` |
| `TestMemoryCeiling100k` | heap 0 MiB / heap_sys 11 MiB | — | 通过 256 MiB 预算 |

### 2.3 pprof 热点 top10（`Parse` 1000 篇，alloc_space）

| # | 函数 | 累计分配 | 占比 |
|---|---|---:|---:|
| 1 | `golang.org/x/net/html.Parse`（来自 `plainText` 与 gofeed 内部） | 234.19 MB | **65.6%** |
| 2 | `gofeed.(*Parser).Parse*` | 153.36 MB | 42.9% |
| 3 | `feed.plainText`（每篇调 2 次） | 125.34 MB | 35.1% |
| 4 | `gofeed.DefaultRSSTranslator.translateFeedItem` | 116.85 MB | 32.7% |
| 5 | `gofeed.firstImageFromHtmlDocument` | 112.85 MB | 31.6% |
| 6 | `bluemonday.(*Policy).Sanitize`（`SanitizeHTML`） | 52.68 MB | 14.8% |
| 7 | `feed.buildItems` | 184.41 MB | 51.7% |
| 8 | `xml.(*Decoder).Token` | 27.0 MB | 7.6% |
| 9 | `xml.(*Decoder).unmarshal` | 11.5 MB | 3.2% |
| 10 | `html.(*TokenzierFragment)`（bluemonday 内部） | 233.86 MB | 65.5% |

（10 次迭代合计 357 MB，折算每 1000 篇 35.7 MB。）

**可执行结论**
- **P1-1**：`plainText` 每篇跑 2 次（`feed.go:390` 算 summary、`feed.go:409` 算 ContentText），是自有代码里最大的单点分配。A/B 实测（只改这一处，仓库副本内）：**33.6 → 29.0 ms（−13.7%）、31.87 → 26.20 MB（−17.8%）、222k → 197k allocs（−11%）**。改法：先算 `contentText := plainText(content)`，`summary` 在 `it.Description` 与 `content` 相同时直接复用并截断到 240 字。
- **P1-2**：`Fetch` 在 `Parse` 之后又调了一次 `DiscoverLinks`（`feed.go:147` vs `feed.go:169`），实测多得 **11.2 ms/1000 篇（占解析时间 29%）**。改法：`Parse` 已返回 `HubURL/SelfURL`，`Fetch` 删掉第二次调用，只在 `res.HubURL==""` 时用 HTTP `Link` 头兜底。
- **P1-3**：`gofeed.firstImageFromHtmlDocument` 花 112.85 MB（31.6%）解析 HTML 找首图，而我们的 `feed.Item` 根本不带 `Images` 字段、`rewriteImages` 里还写着 `_ = images`（`articles.go:271`）——这份开销纯属白付。改法：`gofeed.NewParser()` 上设 `RSSTranslator: &gofeed.DefaultRSSTranslator{DisableContentImageScan: true}`（该库 v1.7.0 已提供此开关，见 `translator.go:30-35`）。

### 2.4 列表查询与索引（`EXPLAIN QUERY PLAN` 实测）

生产查询 `internal/store/articles.go:437-447` 的计划：

```
SCAN a
SEARCH s USING INDEX subscriptions_user_source_uq (user_id=? AND source_id=?) LEFT-JOIN
SEARCH b USING INDEX sqlite_autoindex_article_bodies_1 (article_id=?) LEFT-JOIN
SEARCH st USING INDEX sqlite_autoindex_user_article_states_1 (...) LEFT-JOIN
CORRELATED SCALAR SUBQUERY 1
SEARCH am USING COVERING INDEX article_media_article_idx (article_id=?)
USE TEMP B-TREE FOR ORDER BY        ← 真正的成本
```

`articles_source_sort_idx`（`schema.sql:293-298`）**完全没被用上**。原因是它的前缀是 `source_id`：
只有当 `source_id` 被约束成单个值时，`(source_id, expr, id)` 才能提供 `ORDER BY expr, id` 的顺序；
全局列表（`source_id` 来自 JOIN）下无法利用，于是退化成「全表扫 + 排序 10 万行」。

我做了三组对照（同一份 10 万篇数据，同一 SELECT 列）：

| 形态 | 计划 | 耗时 |
|---|---|---:|
| 生产查询（OR + JOIN） | `SCAN a` + TEMP B-TREE | 112.6 ms |
| 去掉 `OR st.is_starred=1` | 仍然 `SCAN a` + TEMP B-TREE | 118.7 ms（**无改善**） |
| `source_id` 用字面量 `IN (?)` 固定单源 | `SEARCH a USING INDEX articles_source_sort_idx` | **57.6 µs** |
| **加全局排序索引后（生产查询原样）** | `SCAN a USING INDEX articles_global_sort_idx`（无 TEMP B-TREE） | **0.34 ms** |

**P0-1 的可执行改动**（唯一 DDL，已在副本上验证）：

```sql
CREATE INDEX articles_global_sort_idx
    ON articles((COALESCE(NULLIF(published_at,0),fetched_at)) DESC, id DESC);
```

端到端验证（副本里改 `schema.sql` 后跑门禁测试）：

| 指标 | 改前 | 改后 | 倍数 |
|---|---:|---:|---:|
| `GET /articles?limit=50` p50（10 万篇） | 88.29 ms | **0.699 ms** | 126× |
| p95 | 155.79 ms | **1.546 ms** | 101× |
| `TestAPILatency100k` 总耗时 | 18.96 s | 4.26 s | 4.4× |

代价（同 harness A/B 实测）：批量入库 577.4 → 561.4 篇/s，**−2.8%**。
额外建议：给「单订阅视图」保留现有的 `articles_source_sort_idx`（单源场景 57.6 µs 已是最优），
两索引各司其职，不要互相替代。

**其它索引问题**

- **P0-5**：`ListSubscriptions`/`GetSubscription` 用 `LEFT JOIN websub_subscriptions w ON w.topic_url=...`
  （`subscriptions.go:193`、`:220`），但 `websub_subscriptions` 只有 `topic_hash` 唯一索引，
  计划里是 `SCAN w LEFT-JOIN`——每行一次全表扫。改法：`CREATE INDEX websub_subscriptions_topic_url_idx ON websub_subscriptions(topic_url);`
  或改为按 `topic_hash` 关联。
- **P1-4**：`MarkAllRead` 逐篇 `INSERT ... ON CONFLICT`（`sync.go:309-316`），N 篇 = N 条语句。
  改法：`INSERT INTO user_article_states SELECT ... FROM articles ... ON CONFLICT(...) DO UPDATE` 一条语句。
- **P1-5**：`RefreshSubscriptionStats`（`subscriptions.go:428-442`）是全用户重算，而 `fetchSource`
  按订阅者循环调用它（`fetch.go:127`）、`websub` push 也照样循环（`websub.go:257`）→ 同一用户 N 次全量重算。
  改法：一次抓取结束后对去重后的 user 集合调用一次，或改成只算 `source_id=?` 的单源增量。
- **P1-6**：`Changes` 的 N+1（`sync.go:102-147`）：一页 500 条要发 500 次 `articleSummaryByID`/`GetArticleState`。
  实测 27.7 ms、38.5k allocs。改法：按 `entity_type` 批量 `IN (...)` 一次捞、内存拼装。

### 2.5 未测项（需真实环境，命令可直接执行）

```sh
# 1) 数据竞争（本机缺 gcc，-race 无法启用：cgo: C compiler "gcc" not found）
CGO_ENABLED=1 go test -race ./... -count=1

# 2) 真实公网抓取的吞吐 / 失败率（httptest 不含 RTT、TLS、重定向）
RUN_PERF=1 go test ./internal/server -run TestFetchThroughput100 -v

# 3) 10 万篇下的写入并发（WAL + busy_timeout，多写者争锁）
go test ./internal/store -run '^$' -bench BenchmarkIngestBatch50 -benchtime=2s -count=5 -cpu=1,4,8

# 4) 大 Feed 的解析内存峰值（MaxFeedBytes = 10 MB，实测 1000 篇/29 MB 分配 → 10 MB 输入预计 300 MB 级）
go test ./internal/feed -run '^$' -bench BenchmarkParse1000Items -benchmem -memprofile=/tmp/mem.out

# 5) 真机（Android emulator / iOS simulator）离线冷启动与增量同步耗时
#    见 docs/ANDROID-ENV.md、docs/IOS-ENV.md 的环境搭建段落
```

---

## 3. Bug 清单

### 3.1 静态检查现状

| 检查 | 命令 | 结果 |
|---|---|---|
| `go vet` | `go vet ./...` | **失败**：`internal/server/static.go:11:12: pattern dist: no matching files found`（先构建前端才能跑） |
| `golangci-lint`（默认集） | `golangci-lint run` | 0 issues（但仓库无 `.golangci.yml`，默认只跑 errcheck/govet/ineffassign/staticcheck/unused） |
| `golangci-lint`（扩展集） | `--enable=gosec,bodyclose,rowserrcheck,sqlclosecheck,noctx,misspell,unparam,prealloc,errorlint,contextcheck,nilerr,unconvert` | **75 issues**：noctx 32、gosec 21、contextcheck 7、errorlint 6、bodyclose 3、sqlclosecheck 3、unparam 2、nilerr 1 |
| Web lint / typecheck | `npm run lint` / `tsc --noEmit` | **不存在**：`web/package.json` 只有 `dev/build/preview/test`，没有 lint 与类型检查脚本 |
| Go 测试 | `go test ./... -short` | 全部通过（server 15.9 s / store 4.0 s） |
| Web 测试 | `npm test` | 25 用例通过（outbox 8 + vitest 17） |

noctx 的 32 条都指向 store 层用 `db.Begin/Query/Exec` 而非 `...Context`，是**一类**改动（给 store 全部方法加 `ctx`）。
gosec 的 21 条里 G124（cookie）是误报（`Secure/HttpOnly/SameSite` 都设了，gosec 看不到动态 `Secure`），
G202（SQL 字符串拼接）三处拼接的都是常量片段、参数全部占位，也非注入；其余见下。

### 3.2 严重（会丢数据 / 让功能整体不可用）

**B1｜无日期文章被存成 -62135596800，排序与日期过滤全部失真**
- 位置：`internal/store/articles.go:176`（`unix(in.PublishedAt)`）、`internal/store/articles.go:433,438,446`、`internal/store/schema.sql:293-298`
- 触发：`feed.Item.PublishedAt` 为零值（Atom 无 `<published>/<updated>`、RSS 无 `<pubDate>`），`buildItems` 会原样传零值。
- 证据：实测入库后 `published_at = -62135596800`（`time.Time{}.UTC().Unix()`），`COALESCE(NULLIF(published_at,0),fetched_at)`
  的兜底**永远不触发**（NULLIF 比的是 0，不是零值时间）。后果：这类文章永久沉底、`published_after/published_before` 判断错、
  API 返回 `published_at: "0001-01-01T00:00:00Z"`，Web 显示成 `01/01 08:00`。
- 客户端已经绕过：`SyncEngine.kt:37` 用 `publishedAt.takeIf { it > 0 } ?: fetchedAt`——服务端没做。
- 改动：`upsertArticleTx` 里改为「`in.PublishedAt.IsZero()` 时写 0」，并把 `articles_source_sort_idx` / 新索引的表达式保持
  `COALESCE(NULLIF(published_at,0),fetched_at)`；配一次数据修复 `UPDATE articles SET published_at=0 WHERE published_at<-1;`。

**B2｜同一篇文章重复引用同一张图 → 整批入库失败**
- 位置：`internal/store/articles.go:303-306`（`role='inline', position=0` 写死）+ `internal/store/schema.sql:347`（`UNIQUE (article_id, asset_id, role, position)`）
- 触发：正文里同一个 `src` 出现两次（teaser 与正文重复、`<picture>` 多源等）。
- 证据：实测 `constraint failed: UNIQUE constraint failed: article_media.article_id, article_media.asset_id, article_media.role, article_media.position`，
  **`articles persisted=0`**——`UpsertArticles` 整事务回滚，随后 `recordFetchFailure` 累加失败计数，20 次后 `status='paused'`，订阅永久停更。
- 改动：`position` 用真实序号（`walkRewrite` 里维护 `imgIndex`），并给该 UNIQUE 加 `ON CONFLICT DO NOTHING`
  （或改成 `INSERT ... ON CONFLICT(article_id,asset_id,role,position) DO NOTHING`）；配一条回归测试。

**B3｜干净检出无法编译（阻断 CI 与新环境）**
- 位置：`internal/server/static.go:11`（`//go:embed dist`）、`Makefile:test`、`scripts/test.sh`
- 证据：`go build ./...` / `go vet ./...` / `go test ./...` 在未跑 `npm run build` 时全部失败：
  `pattern dist: no matching files found`。`scripts/test.sh` 先跑 `go test ./...` 再谈 lint，`make test` 同理 → **新克隆必然红**。
- 改动：加 `web/dist/.gitkeep` + 把 `dist/index.html` 生成纳入 `test` 前置（`web-build: ; cd web && npm ci && npm run build`），
  或把 `staticHandler` 拆成独立包并用 `os.DirFS` 兜底。

### 3.3 高（功能缺陷）

**B4｜`handleBatchState` 不是批量的：200 条 = 200 个事务，且所有失败都报 404**
- 位置：`internal/server/handlers.go:548-562`（循环里 `s.store.SetArticleState`）、`:555`（`err != nil` 一律 `not_found`）
- 证据：实测 200 条 **357 ms**（单条 1.79 ms）。
- 改动：store 新增 `SetArticleStates(userID, []Item)` 单事务单批次；错误按 `errors.Is(err, ErrNotFound)` / `ErrInvalid` 区分。

**B5｜`GetArticlesByIDs` 是 N+1，`/articles/batch` 直接放大**
- 位置：`internal/store/articles.go:566-581`（循环 `GetArticle`，每篇 1 次主查询 + 1 次 `ArticleAssets`）
- 证据：50 篇 **6.76 ms / 8,601 allocs**（单篇查询 ~135 µs）。
- 改动：一条 `WHERE a.id IN (...)` + 一条 `article_media` 批量查，内存归并。

**B6｜`/sync/changes` 一页 500 条要发 500 次点查**
- 位置：`internal/store/sync.go:102-147`
- 证据：**27.7 ms / 38,558 allocs**。
- 改动：见 P1-6。

**B7｜OPML 导入为每条订阅起一个 goroutine，无上限**
- 位置：`internal/server/opml.go:124-126`（`for _, id := range importedSubs { go func(id){ refreshSubscription }(id) }`）
- 触发：导入 1000 条 OPML（上限恰好是 1000）→ 1000 个 goroutine 同时做 HTTP 抓取（`Fetcher.Timeout=20s`）。
- 影响：瞬时内存与文件句柄、对目标站点的并发冲击、SQLite 单写者排队。
- 改动：复用 `fetchDue` 里的 `sem := make(chan struct{}, 4)` 模式，或改成入队 + 后台 worker。

**B8｜后台 goroutine 全部脱离生命周期管理**
- 位置：`handlers.go:304`（新建订阅）、`handlers.go:377-385`（手动刷新）、`handlers.go:597-605`（全部已读）、
  `handlers.go:635-654`（全文抓取）、`opml.go:125`、`fetch.go:124`（WebSub）
- 问题：全部 `context.Background()`，`Server.Run` 在 `ctx.Done()` 后直接返回，`main.go` 随后 `app.Close()` 关闭 DB
  → 退出瞬间仍在跑的 goroutine 会拿到 `sql: database is closed`，写操作可能半途丢失。
- 改动：Server 持有 `sync.WaitGroup` + 一个可取消的 `baseCtx`，`Close()` 先 `cancel()` 再 `wg.Wait()` 再关库。
  这也顺带修掉 golangci-lint 的 7 条 `contextcheck`。

**B9｜`UpdateSubscription` 的版本校验不是原子的（丢更新）**
- 位置：`internal/store/subscriptions.go:261-322`：先在事务外 `GetSubscription` 比对 `p.Version`，随后
  `UPDATE subscriptions ... WHERE id=? AND user_id=? AND deleted_at IS NULL`（**没有 `AND version=?`**）。
- 触发：两个客户端同时 PATCH 同一订阅（移动端 + Web 很常见），后写者静默覆盖前者，且两个请求都返回 200。
- 改动：`UPDATE ... WHERE id=? AND user_id=? AND version=?` + `RowsAffected==0 → ErrConflict`。

**B10｜保留期与条数上限是空配置**
- 位置：`schema.sql:247-250`（`retention_days`/`max_articles`）、`subscriptions.go:142`（写入）、`handlers.go:257-258`（API 暴露）
- 问题：全仓库只有写入与读取，**没有任何清理逻辑**；`maintenance` 只清 `sync_changes`/会话/审计（`store/maintenance.go`）。
  `quota_bytes` 同理（`store.go:389` 暴露 `quota_bytes`，无任何配额校验）。
- 影响：用户把 `retention_days` 设成 7 天，7 天前的文章照样在库里；`max_articles` 设成 100，实际可以无限增长。
- 改动：`CleanupChanges` 里加按订阅的 `DELETE FROM articles WHERE source_id=? AND ... NOT IN (SELECT newest N)`；
  或先把这两个字段从 API/UI 撤下，避免「设置了但没生效」的误导。

**B11｜`article_bodies.image_count` 恒为 0**
- 位置：`internal/store/articles.go:212`（`len(in.Images)`）、`:271`（`_ = images`）
- 问题：`ArticleInput.Images` 从未被任何调用方赋值（`fetch.go:103-107`、`websub.go:242-246` 都没传），
  所以 `image_count` 永远是 0，而 fulltext 分支用的是 `strings.Count(bodyHTML, "<img")`（`fulltext.go:47`）——两套口径。
- 改动：feed 分支同样 `strings.Count(html, "<img")`，删掉 `ImageInput` 与 `Images` 字段（−10 行）。

### 3.4 中（安全 / 资源）

**B12｜文章 HTML 里的 `data:` 链接能穿过清洗器（iOS 上是可执行的注入面）**
- 位置：`internal/feed/feed.go:324` `p.AllowURLSchemes("http", "https", "data")`
- 证据（实测清洗器输出）：
  `<a href="data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==">` **原样保留**。
  `javascript:`、`onload`、`<iframe>`、`<form>`、`<meta refresh>`、`<base>`、`srcset` 内的 `data:` 均被正确清除。
- 影响：Web 端有 `script-src 'self'` 且浏览器普遍禁跳 `data:`，风险低；**iOS 的 `ArticleWebView`
  用 `WKWebView.loadHTMLString(baseURL: nil)` 渲染同一份 HTML，点击该链接即在 WebView 内打开一段可执行 JS 的文档**。
- 改动：`AllowURLSchemes("http","https")` + `p.AllowDataURIImages()`（只允许 `<img src>` 用 `data:`）；
  同时给 `ArticleWebView` 设 `WKNavigationDelegate.decidePolicyFor` 只放行 http/https。

**B13｜SSRF 存在 DNS rebinding 窗口（校验与拨号分两次解析）**
- 位置：`internal/feed/feed.go:292-301`（`net.DefaultResolver.LookupIPAddr` 校验）、`:109`（`f.Client.Do` 再解析一次）、
  `internal/server/assets.go:61`（同样模式）
- 说明：`ValidateURL` 只校验「此刻解析到的 IP」，`http.Client` 拨号时会重新解析。攻击者用 TTL=0 的域名即可把
  第一次解析指到公网、第二次指到 `127.0.0.1`。重定向有 `CheckRedirect=ValidateURL` 兜着，但首次请求没有。
- 改动：给 `Fetcher.Client` 注入 `DialContext`，在实际拨号时对 `net.IP` 再做一次 `isPrivateIP` 判断并拒绝（校验点前移到拨号处）。
- 严重级别：中（需要攻击者能让用户订阅其域名）；标为**存疑**的一点是——`AllowPrivate=false` 是默认值吗？
  是（`cmd/rssd/main.go:26` 默认 false），所以默认部署受影响。

**B14｜WebSub push / OPML 上传的超大请求被静默截断而不是拒绝**
- 位置：`internal/server/websub.go:187`（`io.LimitReader(r.Body, 10<<20)`）、`internal/server/opml.go:49`（`5<<20`）
- 问题：超过 10 MB 的 push 被截断后照常 `feed.Parse`，得到「invalid feed」或残缺条目；应返回 413。
- 改动：先看 `r.ContentLength`，超限直接 `writeProblem(413, "payload_too_large")`；无 `ContentLength` 时用 `LimitReader(limit+1)` 再判 `len>limit`。

**B15｜`materializeAsset` 并发重复下载 / 无单飞**
- 位置：`internal/server/assets.go:60-112`
- 触发：文章页一次渲染 20 张图，浏览器并发请求；同一 asset 被两个请求同时 `StorageKey == ""` 命中，双下载双写。
- 改动：`Server` 增加 `singleflight`（或按 assetID 的 `sync.Mutex` 表，`fetch.go:57` 的 `lockSource` 已有同款写法）。
- 附：`assets.go:56` 对需要鉴权的用户私有资源回了 `Cache-Control: public`，应改 `private`（否则共享缓存会串号）。

**B16｜`rows.Err()` 未检查 / `rows.Close` 未 defer**
- 位置：`internal/store/articles.go:221-239`、`:332-352`、`internal/store/fulltext.go:63-81`（golangci-lint `rowserrcheck` 3 条、`sqlclosecheck` 3 条）
- 影响：跨连接读中断（`interrupted`）会被当成「读到了 0 行」静默吞掉。
- 改动：统一 `defer rows.Close()` + 循环后 `if err := rows.Err(); err != nil { return err }`。

**B17｜错误包装不一致，`ErrExists` 判断脆弱**
- 位置：`internal/server/opml.go:82,108`（`err == store.ErrExists`）、`internal/migrate/freshrss.go:65,111`（`err != store.ErrExists`）
- 问题：`CreateSubscription` 目前裸返回 `ErrExists`，一旦某天改成 `fmt.Errorf("...: %w", ErrExists)`
  （仓库里其它错误全是这种风格），这两处判断全部失效，导入会把「已存在」记成错误。
- 改动：全部改 `errors.Is`（golangci-lint `errorlint` 6 条）。

**B18｜`subscriptions.go:87` 丢掉了底层错误**
- 位置：`return "", fmt.Errorf("%w: %v", ErrInvalid, err)` —— `%v` 应改 `%w`，否则 `url.Parse` 的具体原因无法 `errors.Is/As`。

### 3.5 低 / 存疑

| # | 位置 | 问题 | 级别 |
|---|---|---|---|
| B19 | `internal/store/articles.go:250-252` | `html.Parse` 失败时 `return htmlText, nil` 静默降级（`docs/BUGS.md` B01 声明「不再静默返回原文」，与代码不符） | 低（行为可接受，注释与文档需对齐） |
| B20 | `internal/store/articles.go:321-329` | `ensureAssetURL` 把 `sha256("url:"+original)` 写进 `media_assets.sha256`，而该列是内容寻址语义且带 UNIQUE → 内容级去重永远不发生，`ref_count` 也只是按 URL 计数 | 低（设计债） |
| B21 | `internal/server/server.go:509-525` `intQuery` / `internal/store/articles.go:506` `decodeCursor` | `fmt.Sscanf` 接受 `"10abc"→10`、`"12abc"→12`，非法输入静默变合法值 | 低 |
| B22 | `internal/server/handlers.go:453` | `If-None-Match` 只做「整串相等」比较，不支持逗号列表与弱校验 `W/"..."`；`assets.go:25` 同 | 低 |
| B23 | `internal/store/maintenance.go:41-44` | 注释「Merge FTS segments periodically」写在了 `DELETE FROM auth_audit` 上方，注释与语句错位（真正的 optimize 在 `:58`） | 低（纯清理） |
| B24 | `internal/server/static.go:394` | CSP 注释说「Inline styles are allowed for article HTML」，但清洗器已剥掉 `style` 属性 → 该 `'unsafe-inline'` 是无用放宽 | 低（可收紧 CSP） |
| B25 | `internal/store/sync.go:183` | Bootstrap 的 `snapTime` 是秒级 `fromUnix(snapCreated)`，与快照同秒更新的文章可能重复/漏出 | 存疑（需构造用例确认） |
| B26 | `internal/store/articles.go:599-655` | `SetArticleState` 在事务内用另一个连接 `GetArticleState` 读版本；当前靠 `_txlock=immediate` 的写锁保证一致，一旦去掉该 DSN 参数就会出现读-改-写竞争 | 存疑（现状安全，脆弱） |
| B27 | `internal/server/websub.go:156-184` | `handleWebSubVerify` 未校验请求来源，任何人可对已知 topic 发起 `hub.mode=subscribe` 延长 lease；`unsubscribe` 甚至不进 switch 分支只做标记 | 存疑（依 WebSub 规范验证请求本就无鉴权） |
| B28 | `internal/server/greader.go:25` | ClientLogin 每次登录新建一个**永不过期**的 API token（`ttl=0`），无上限、无回收 → `api_tokens` 单调增长 | 低 |
| B29 | `internal/server/greader.go:150` | `handleGReaderEditTag` 把 `SetArticleState` 的错误整个丢弃（`_, _, _ =`），非法 article id 也回 `OK` | 低 |
| B30 | `internal/feed/feed.go:415` | 退化判定 `invalid > len(items)/20`，当 `len(items)<20` 时阈值为 0 → 只要有 1 条重复 GUID 就整体切换 guid 策略 | 存疑（可能是有意为之，需确认） |

### 3.6 分页 / 幂等 / 时区 —— 逐项结论

| 类别 | 结论 |
|---|---|
| 分页 | 列表用 keyset（`encodeCursor` 含 `sort_ts|id`），`LIST/NEXT` 语义正确；`ListUsers`/`ListAuthAuditPage`/`ListAudit` 也是 keyset。唯一问题见 B21（游标解析宽松）与 P0-1（排序没走索引，分页深度不影响正确性只影响速度） |
| 幂等 | `handleUpdateState` / `handleBatchState` 有 `Idempotency-Key` + 请求体哈希比对 + 冲突 409，实现正确；`IdempotencyPut` 用 `ON CONFLICT DO NOTHING` 防重复写。缺口：**`mark-all-read`、`/subscriptions/{id}/refresh`、`/fulltext` 没有幂等保护**，重试会重复创建 job |
| 时区 | store 层统一 `t.UTC().Unix()`（`store.go:360`），API 统一 `fromUnix(...).UTC()`，时区处理是**正确**的。唯一时间类 bug 是 B1（零值时间哨兵），不是时区 |
| XML / 超大响应 | `xml.Decoder` 不展开自定义实体，XXE/billion-laughs 不成立；`MaxFeedBytes=10MB` 有 `limit+1` 判定并报错（`feed.go:130-136`）；`MaxPageBytes`、`maxAssetBytes` 同样正确。缺口只有 B14（WebSub/OPML 截断而不拒绝）与内存放大：10 MB 输入 → 实测 35.7 MB/1000 篇的分配密度，最坏情况预计 300 MB 级峰值（**未测**，命令见 2.5 第 4 条） |

---

## 4. 打磨清单

### 4.1 UI 一致性（对照《前端 UI 与交互开发规范》实测）

先说结论：**Web 侧的令牌纪律是全仓库最好的一块**，不需要大改。

| 检查项 | 结果 | 证据 |
|---|---|---|
| 只用 `--ds-*`、无硬编码色值 | ✅ 通过 | `style.css` 中 `--ds-` 出现 422 次；`#hex`/`rgba(` 在令牌定义之外 **0 处** |
| 间距只取刻度 | ✅ 通过 | 非刻度值（5/7/9/10/14/18/20px）**0 处** |
| 圆角只取 4/8/12/16 | ✅ 通过 | 非规范圆角 **0 处** |
| 44px 命中区 | ✅ 通过 | `--ds-hit-area-min:44px`；顶栏 40px 视觉控件用 `::before { inset: calc((44px - 40px) / -2) }` 补足（`style.css:290-294`），符合 §1.6.5 |
| `tabular-nums` | ⚠️ 4 处用了，其中 **1 处**缺配套 | `style.css:313/366/475` 同时有 `font-variant-numeric` + `font-feature-settings:"tnum" 1`；`:983` `.table .num` **只有前者**，与 §1.3.2 的「两者都要」不符 |
| 禁玻璃拟态/渐变/3D | ✅ 通过 | `backdrop-filter`/`gradient`/`perspective`/`rotateX` **0 处** |
| 焦点可见 | ✅ 通过 | `:focus-visible { outline: 2px solid accent; outline-offset: 2px }`（`style.css:157-162`） |
| `prefers-reduced-motion` | ✅ 有 | `style.css:713` |
| 标题均衡换行 | ✅ 有 | `text-wrap: balance` 2 处 |
| 跨端令牌一致 | ❌ 不一致 | 见 D6 表（`danger` 三个值、`on-accent` 两个值） |

**U1** 补齐 `.table .num` 的 `font-feature-settings: "tnum" 1;`（1 行）。
**U2** 统一 `danger`/`on-accent`/`warning` 三端的值（见 D6），并以 Web 的 `style.css` 为准。

### 4.2 错误信息是否可操作

**U3** 服务端把内部前缀直接吐给用户：`s.fail` 对 `ErrInvalid` 用 `err.Error()`（`server.go:472-473`），
而 store 层的错误是 `fmt.Errorf("%w: folder name is required", ErrInvalid)` → 用户看到 `invalid input: folder name is required`。
改动：store 返回结构化错误（`ErrInvalid` + 独立 message 字段），handler 只输出 message。
**U4** `decodeJSON` 把 Go 的 JSON 错误原文透出：`"invalid JSON: json: unknown field \"foo_bar\""`（`server.go:499`）。
改动：未知字段时报「字段 X 不是有效参数」，语法错误时报「请求体不是合法 JSON」。
**U5** `jobView` 把内部错误串直接放进 `error.detail`（`handlers.go:744`），例如 `"fulltext: readability returned an empty or too-short article"`
——这句话对用户不可操作。改动：映射为「该页面无法提取正文，已保留原文」。
**U6** Web 端只有一条 `error` 通道（`App.vue:578` `.toast`），错误与提示共用，且新旧错误会互相覆盖；
`requestFulltext`/`addFeed`/`refresh` 都用固定次数 `setTimeout` 轮询（`App.vue:344-356`、`372-376`、`391-394`），
超时文案与实际原因无关。改动：改用 job 轮询 + 明确的失败原因分级。

### 4.3 空态与加载态

| 位置 | 现状 | 建议 |
|---|---|---|
| `App.vue:527` | 加载中只有一行 `加载中…` | 加骨架屏（列表项 3–5 个占位），并加 `aria-busy="true"` |
| `App.vue:528` | 「没有文章。粘贴一个 Feed URL 开始。」在**任何**筛选/搜索无结果时都出现（包括搜不到） | 区分三种空态：无订阅 / 该订阅无文章 / 搜索无结果（后者附「清除搜索」按钮） |
| `App.vue:548` | 「选择一篇文章」 | 补快捷键提示（`j/k` 上下、`m` 已读、`s` 收藏） |
| `AccountView.vue:173,187` | 空态文案已有 ✅ | — |
| `AdminView.vue:247,313` | 空态文案已有 ✅ | — |
| 离线态 | 只有顶栏一个 `离线` badge（`App.vue:492`） | 加「当前展示缓存内容，上次同步 HH:mm」 |

### 4.4 键盘与无障碍

**U7** 文章列表项不可键盘操作（**最严重的一条**）：`App.vue:529-543` 用 `<article @click="openArticle(a)">`，
无 `tabindex`、无 `role`、无 `keydown` → 违反规范 §3.5.2（禁止用 div/article 模拟按钮）与 §3.5.7。
改动：外层改 `<button type="button" class="item">`（或 `role="button" tabindex="0" @keydown.enter/space`），
并保留内部 `.star` 按钮的 `stopPropagation`。
**U8** 侧栏抽屉无 Esc 关闭（`App.vue:497-524`），违反 §3.5.4。改动：`@keydown.esc` 或在 `document` 上监听。
**U9** toast 无 `role="status"` / `aria-live="polite"`（`App.vue:578`），读屏用户收不到错误。
**U10** 当前选中的订阅/筛选项没有 `aria-current`（`App.vue:498-518`），只有 `.active` 类——违反 §3.1「禁止只靠 class 推状态」。
**U11** `mobileNav` 已有 `:data-state`（`App.vue:497`）✅，但 `aria-expanded` 缺失（§3.1 的示例要求同时给）。

### 4.5 文档与自检脚本缺口

| # | 缺口 | 证据 | 建议 |
|---|---|---|---|
| U12 | benchmark 参数不稳定，导致 `docs/PERFORMANCE.md` 数字不可复现 | 同一 `BenchmarkParse1000Items` 实测 24.3 / 28.0 / 71.4 ms | `-benchtime=2s -count=5`，文档写中位数 + 提交环境 |
| U13 | `docs/PERFORMANCE.md` 把 p95 155 ms 当作「达标」记录 | 预算写的是 `p95 ≤ 200 ms` | 预算改成「p95 ≤ 5 ms」并注明 P0-1 索引后已达 1.55 ms |
| U14 | API 文档覆盖不到一半路由 | `docs/API.md` 有 28 个路径，代码注册 46 个；**未文档化**：`/me`、`/me/password`、`/me/sessions{,/{id}}`、`/me/tokens`、`/auth/tokens/{id}`、`/admin/users{,/{id}}`、`/admin/settings`、`/admin/audit-log`、`/admin/auth-audit`、`/jobs/{id}`、`/websub/callback`、`/reader/*` 五条、`/accounts/ClientLogin` | 补齐，或把 OpenAPI 作为唯一来源生成 |
| U15 | 没有 CI | 无 `.github/`；`scripts/test.sh` 是唯一门禁，且在干净检出上会挂（B3） | 加 CI：`npm ci && npm run build` → `go vet` → `golangci-lint` → `go test -short` → `npm test` |
| U16 | 没有 lint 配置 | 仓库无 `.golangci.yml`，默认只跑 5 个 linter；`web/package.json` 无 lint/typecheck | 落一份 `golangci-lint` 配置（至少 `errcheck,gosec,bodyclose,rowserrcheck,sqlclosecheck,errorlint,noctx`），Web 加 `oxlint`/`eslint` + `vue-tsc --noEmit` |
| U17 | `schema.sql:11` 引用 `db/README.md`，该文件不存在 | `ls db` → 不存在 | 删掉注释或补文件 |
| U18 | `docs/BUGS.md` B01 描述的修复与代码现状不符 | B01 说「不再静默返回原文」，`articles.go:250-252` 仍 `return htmlText, nil` | 更新文档或在代码里对齐 |
| U19 | `docs/` 四份 Phase 文档 + DELIVERY + RELEASE-NOTES 与 CHANGELOG 内容重叠 | 共 2,688 行文档 | 合并压缩（见 A4） |
| U20 | 客户端无「接口契约变更」自检 | Android/iOS 的 DTO 手写、字段名靠约定（D7） | 用 `docs/API.md` 生成或校验 DTO 字段 |

---

## 5. 建议的改动批次（每批可独立验收）

1. **P0 三连**：B3（能让仓库编译）→ P0-1（加索引 + 更新 `docs/PERFORMANCE.md` 预算）→ B1/B2（两个数据正确性 bug + 回归测试）。
2. **抓取路径**：P1-1（`DiscoverLinks` 去重）→ P1-2（`plainText` 只算一次）→ P1-3（关掉 gofeed 首图扫描）→ B11。
   预期：解析 CPU −30%、每 1000 篇少分配 ~7 MB。
3. **批量与同步**：B4/B5/B6 + P1-4/P1-5/P1-6。预期：批量状态 357 ms → 20 ms 量级。
4. **资源与生命周期**：B8（WaitGroup + 可取消 ctx）、B7（并发上限）、B15（单飞）、B12（`AllowDataURIImages`）。
5. **删除与打磨**：X1–X8 + D14/D15（≈68 行）→ U7–U11（无障碍）→ U12–U16（门禁与文档）。

---

## 附：本轮未做（明确说明）

- 未启用 `-race`：容器内无 gcc（`cgo: C compiler "gcc" not found`）。
- 未测真实公网抓取、未测 Android/iOS 真机离线冷启动。
- 未运行 `TestAPILatency100k` 以外的 httptest 压测（如并发 100 的吞吐）。
- 未修改工作区任何文件；所有 A/B 实验在 `/tmp/rssbench` 副本内完成（该目录含若干 `audit_*_test.go`，可复现文中全部数字）。
