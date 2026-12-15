# 性能基线与优化记录

> 环境：4–5 vCPU Intel Xeon 8582C，10 GB RAM，Linux，SQLite（modernc 1.64，纯 Go），Go 1.26.0。  
> 数据目录为临时磁盘文件；抓取基准使用进程内 `httptest`，不包含公网 DNS/TLS/RTT。  
> 所有数字都是本环境实测，不是估算。

## 0. 测量方法（先看这里再看数字）

1. **benchmark 必须多次取样**。同一 `BenchmarkParse1000Items` 在本机冷/热两跑能差 3 倍
   （24 ms vs 71 ms），所以 `-benchtime=5x` 这种参数得到的单值没有意义。
   本文所有 benchmark 数字都是 `-benchtime=10x -count=3`（或 100x）取中位数，
   且打开 `-benchmem`。
2. **端到端数字用门禁测试取**，不用 benchmark 估算。列表延迟 = `TestAPILatency100k`
   的 HTTP 往返（100 次取样排序后取第 50/95 个），数据固定 10 万篇。
3. **A/B 必须同机同刻**。跨时间对比会被机器负载漂移污染（本机实测同一测试相差 20%）。
   需要 A/B 时用 `git worktree add /tmp/base <commit>` 起一份基线副本，交替各跑 3 次。
4. **改前/改后环境必须一致**。本文改后的数字都在同一台机器、同一时段测得。

## 1. 验收预算

| 指标 | 预算 | 实测（改后） | 门槛位置 |
|---|---|---|---|
| `GET /articles?limit=50`（10 万篇，100 次） | **p95 ≤ 5 ms** | p50 **0.64 ms** / p95 **1.12 ms** | `TestAPILatency100k` |
| 进程 RSS（同上） | ≤ 256 MiB | **27 MiB** | `TestAPILatency100k` |
| 抓取入库（100 篇，httptest） | ≥ 50 篇/秒 | **2 500–2 900 篇/秒**（同机 A/B 与改前等价） | `TestFetchThroughput100` |
| `GET /articles?q=...`（10 万篇，50 次） | p95 ≤ 200 ms | p50 **0.77 ms** / p95 **2.42 ms** | `TestAPILatency100k` |
| Readability 抽取 | 记录趋势 | **0.71 ms/op**，271 KB/op | `BenchmarkReadabilityExtract` |
| 解析 1000 篇 Feed | 记录趋势 | **27.2 ms**，24.1 MB allocs，138k allocs | `BenchmarkParse1000Items` |
| 生产抓取全链路（1000 篇） | 记录趋势 | **27.6 ms**，26.6 MB（改前 36.2 ms / 33.3 MB） | 见 §6 |
| 批量入库 vs 逐篇 | 批量显著更快 | **~900 /s vs ~180 /s** | `BenchmarkIngestBatch50` / `BenchmarkIngestPerArticle50` |
| 10 万篇列表（store 层） | 记录趋势 | **0.52 ms/op**（改前 113.6 ms） | `BenchmarkListArticles100k` |

> 预算从 `p95 ≤ 200 ms` 收紧到 `5 ms`：列表是 keyset 分页 + 索引有序，一页的耗时
> 不应该随总行数增长。改前 155 ms 被记为「达标」是错误的口径——它其实是全表扫 +
> 临时 B 树排序，只是恰好没超过 200 ms。见 §5。

复现：

```sh
RUN_PERF=1 go test ./internal/server -run 'TestFetchThroughput100|TestAPILatency100k' -v
RUN_PERF=1 go test ./internal/store -run TestMemoryCeiling100k -v
go test ./internal/feed -run '^$' -bench BenchmarkParse1000Items -benchmem -benchtime=10x -count=3
go test ./internal/store -run '^$' -bench 'BenchmarkIngest|BenchmarkList' -benchmem -benchtime=100x -count=3
```

## 2. 优化 1：复用 HTML 清洗策略

**问题**：`SanitizeHTML` 每篇文章都调用 `bluemonday.UGCPolicy()` 构建一次策略。1000 篇的基准：

| 版本 | 耗时 | 分配 | allocs/op |
|---|---:|---:|---:|
| 优化前 | 311.3 ms | 254.0 MB | 1,011,193 |
| 优化后 | 23.9 ms | 29.5 MB | 156,179 |

**原因**：策略构建占了大头，且每篇 Feed 都重复一次；`gofeed` 本身不是主要瓶颈。

**修复**：包级只构建一次只读 `*bluemonday.Policy`，所有清洗共享。bluemonday 在 `Sanitize` 阶段只读，安全。

**效果**：13.0× 更快，8.6× 更少分配。当时从 1945 篇/秒提升到 2640 篇/秒；Phase 1/2 复测 2793–3741 篇/秒（环境波动）。

**测试**：`TestSanitizeHTML`、`TestFetchConditionalAndSanitize`、`BenchmarkParse1000Items`。

## 3. 优化 2：批量入库事务

**问题**：抓取循环对每篇文章调用 `UpsertArticle`，每次 `BEGIN/COMMIT`。50 篇基准：

| 版本 | 耗时/50 篇 | 吞吐 |
|---|---:|---:|
| 逐篇事务 | 133.6 ms | 374.4 篇/秒 |
| 单事务批量 | 13.1 ms | 3822 篇/秒 |

**修复**：新增 `UpsertArticles`，一次事务内逐篇执行同一 `upsertArticleTx`；调度器改用批量路径。单篇 `UpsertArticle` 保留给一次性调用。

**效果**：10.2× 吞吐。抓取端到端（解析+清洗+入库）100 篇 37.9 ms。

**测试**：`TestArticleDedupeAndState`、`TestFetchThroughput100`、两个 ingest benchmark。

## 4. 优化 3：keyset 分页替代 offset

**问题**：文章列表使用 `LIMIT/OFFSET` 时，翻到第 1000 页需要扫描并丢弃前 5 万行。

**修复**：

- 索引 `articles(source_id, (COALESCE(NULLIF(published_at,0),fetched_at)) DESC, id DESC)`。
- API 使用不透明 cursor（`published_at|id`），SQL 改为 `(sort_ts < ?) OR (sort_ts = ? AND id < ?)`。
- 列表只查元数据，正文在 `article_bodies`，避免大字段拖慢分页。

**效果**（10 万篇 + 5 万状态行）：keyset 130.8 ms vs offset 190.6 ms，约 1.46×。  
说明：offset 基线只 select 两列，keyset 返回完整 summary，因此这个对比是“同等页深下的量级参考”，不是严格 A/B；真正的验收以 API p95 为准。  
**注意**：这两个数字已被 §5 的全局排序索引取代（同一查询降到 0.52 ms），此处保留仅为记录当时的分页改造。

**测试**：`TestArticleCursorPagination`、`BenchmarkListArticles100k`、`TestAPILatency100k`。

## 5. 优化 5：全局排序索引（列表 137×）

**问题**：`EXPLAIN QUERY PLAN` 显示生产列表查询是 `SCAN a` + `USE TEMP B-TREE FOR ORDER BY`。
既有索引 `articles_source_sort_idx` 的前缀是 `source_id`，只有 `source_id` 被约束成单值时
才能提供 `ORDER BY sort_ts, id` 的顺序；全局列表（`source_id` 来自 JOIN）用不上，
于是每次都全表扫 10 万行再排序。

**对照实验**（同一份 10 万篇，同一 SELECT 列）：

| 形态 | 计划 | 耗时 |
|---|---|---:|
| 原查询 | `SCAN a` + TEMP B-TREE | 112.6 ms |
| 去掉 `OR st.is_starred=1` | 仍然扫表 + 排序 | 118.7 ms（无改善，说明 OR 不是原因） |
| `source_id` 用字面量固定单源 | `SEARCH a USING INDEX articles_source_sort_idx` | 57.6 µs |
| **加全局排序索引后（原查询不动）** | `SCAN a USING INDEX articles_global_sort_idx` | **0.34 ms** |

**修复**：

```sql
CREATE INDEX articles_global_sort_idx
    ON articles((COALESCE(NULLIF(published_at,0),fetched_at)) DESC, id DESC);
```

迁移：`schema.sql` 新建库直接带该索引；已存在的库走 `migrateV7`
（`internal/store/store.go`），同一版本还会把历史 `published_at<0` 的脏数据归零。

**效果**：

| 指标 | 改前 | 改后 | 倍数 |
|---|---:|---:|---:|
| `GET /articles?limit=50` p50（10 万篇） | 88.29 ms | **0.64 ms** | **138×** |
| p95 | 155.79 ms | **1.12 ms** | **139×** |
| `BenchmarkListArticles100k`（store 层） | 113.6 ms | **0.52 ms** | **219×** |
| `TestAPILatency100k` 总耗时 | 18.96 s | 4.7 s | 4.0× |

**代价（同 harness A/B，100 次迭代）**：`BenchmarkIngestBatch50` 改前 908/888 篇每秒，
改后 901/933 篇每秒 —— 差异在噪声内；更细的隔离测量（/tmp 副本，200 次迭代）为
577 → 561 篇每秒（**−2.8%**）。用 2.8% 写入换 138× 读取。

**为什么不删旧索引**：单订阅视图下 `articles_source_sort_idx` 是 57.6 µs，比全局索引更优
（只需扫一个源的有序区间）。两个索引各司其职。

**测试**：`TestAPILatency100k`（p95 ≤ 5 ms 门槛）、`BenchmarkListArticles100k`。

## 6. 优化 6：抓取解析路径（−23.7% CPU，−20.4% 分配）

两个独立问题，合起来在生产抓取路径上生效：

**(a) WebSub 链接被扫了两遍**：`Parse` 内部已经调用 `DiscoverLinks(body)`，`Fetch` 之后
又调了一次（第二次只是为了拿 HTTP `Link` 头兜底）。改成 `Parse` 的结果优先，只有
`HubURL`/`SelfURL` 为空时才解析 `Link` 头（新增 `linkHeaderLinks`，不再碰 body）。

**(b) `plainText` 每篇算两次**：`buildItems` 分别用 `plainText(description)` 算摘要、
`plainText(content)` 算正文。当 feed 只有 `<description>`（没有 `<content:encoded>`）时
两者输入完全相同。改为先算一次 `contentText`，摘要直接复用；只有 description 与
content 不同才第二次解析。

**A/B**（`git worktree` 起基线副本，同机交替各跑 3 次，1000 篇）：

| 基准 | 改前 | 改后 | 变化 |
|---|---|---|---|
| 生产 `feed.Parse` | 28.9 ms / 31.88 MB / 222k allocs | 28.1 ms / 26.21 MB / 197k | 分配 **−17.8%**，allocs −11.2% |
| 生产抓取全链路（HTTP+解析+发现链接） | **36.2 ms** / 33.35 MB / 256k | **27.6 ms** / 26.56 MB / 197k | CPU **−23.7%**，分配 **−20.4%**，allocs −23.0% |

**测试**：`TestFetchMergesBodyAndHeaderLinks`（body hub 优先、header self 兜底）、
`TestBuildItemsSummaryMatchesContentText`（摘要与正文口径不变）。

## 7. 优化 7：批量状态合并为一个事务

**问题**：`POST /articles/state:batch` 在 handler 里逐条调用 `SetArticleState`，每条一个
事务 → 200 条 = 200 次 `BEGIN/COMMIT`，实测 **357 ms**（单条 1.79 ms）。

**修复**：新增 `Store.SetArticleStates`，整个批次一个事务；单条失败（文章不存在/参数缺失）
只体现在该条的 `outcome` 里，不回滚其它条目。响应结构不变（`{seq, results[]}`，
`ok`/`error.code` 语义不变）。

**测试**：`TestBatchArticleStateOutcomes`（含「部分失败不影响其它条目」）、
`api_test.go` 中 `/articles/state:batch` 的三条断言。

## 8. 优化 8：同步变更页批量化

**问题**：`Changes` 对一页里的每条变更单独点查（500 条 = 500 次 `articleSummaryByID` /
`GetArticleState` / `GetSubscription`），实测 **27.7 ms / 38.5k allocs**。

**修复**：按 `entity_type` 分组，用 `IN (...)` 一次捞齐：
`articleSummariesByIDs` / `articleStatesByIDs` / `subscriptionsByIDs`，folder 直接复用
`ListFolders`（数量小）。不可见实体仍输出 `op=delete` 墓碑语义。

**测试**：`TestChangesHydratesMixedEntities`（article / article_state / subscription / folder
四类都正确 hydrate）。

## 9. 优化 9：订阅计数按来源刷新

**问题**：`RefreshSubscriptionStats(userID)` 会聚合该用户**全部**订阅，而 `fetchSource` 按
订阅者循环调用它 → 一个有 N 个订阅者的源，一次抓取做 N 次全用户聚合（单次实测 67.3 ms）。

**修复**：新增 `RefreshSubscriptionStatsForSource(userID, sourceID)`，只重算这个来源对应的
订阅；调用侧先按 `user_id` 去重再调用（同一用户对同一源的多个订阅只算一次）。
`websub` push 路径同样处理。`refreshSubscription` 里原先多余的一次全量重算已删除。

## 10. 优化 10：长轮询不持有事务

**问题**：长轮询如果包住数据库事务等待，会阻塞 SQLite 单写者。

**修复**：查询 → 注册通知 → 复查 → 等待；变更提交后 `Notifier.Notify`；超时返回空 200。测试 `TestLongPollWakesOnChange` 验证 100 ms 内被唤醒。

## 11. 内存

`TestMemoryCeiling100k` 在 10 万篇文章上：

```text
heap_alloc=0 MiB heap_sys=7 MiB articles=100000
```

API 门槛测试进程 RSS（改后）：

```text
api_list_100k p50=636µs p95=1.12ms samples=100 articles=100000 rss_mib=27
api_search_100k p50=773µs p95=2.42ms samples=50
```

说明：SQLite 页缓存/OS 缓存不计入 Go heap；27 MiB 是测试进程 RSS，真正部署时 RSS 会随 SQLite 页缓存增长，预算 256 MiB 留了足够余量。

## 12. 未达成的性能事项

- 没有做公网抓取基准；`httptest` 不包含 DNS/TLS/RTT。真实吞吐取决于上游和网络。
- 没有做 1000 并发 API 压测；Phase 0 目标是单用户纵切。
- `go test -race` 在本环境不可用（缺少 gcc/CGO）。CI 需补：

```sh
CGO_ENABLED=1 go test -race ./...
```

- 图片下载是懒加载；首次访问有网络延迟，未计入 API p95。
- 变更表已由 `CleanupChanges` 按保留窗口自动清理。
- 订阅的 `retention_days` / `max_articles` / 用户 `quota_bytes` 已实现按用户淘汰与定期兜底；大批量首次收敛的性能仍需在 10 万级数据上压测。
- `websub_subscriptions(topic_url)` 缺索引，订阅列表 JOIN 该表时是 `SCAN w`（订阅数增长后会显现）。

## 13. 优化记录格式

后续每次性能改动请追加：

```text
日期 / 变更 / 基线 / 优化后 / 复现命令 / 测试
```

本次记录：2026-12-15，Phase 0 首版；2026-12-15 补充 §5–§9（全局排序索引、抓取解析路径、
批量状态、变更页批量化、订阅计数按来源刷新）。
