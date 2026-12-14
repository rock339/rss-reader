# 性能基线与优化记录

> 环境：5 vCPU AMD EPYC 9Y24，10 GB RAM，Linux，SQLite 3.46，Go 1.26.0。  
> 数据目录为临时磁盘文件；抓取基准使用进程内 `httptest`，不包含公网 RTT。  
> 所有数字都是本环境实测，不是估算。

## 1. 验收预算

| 指标 | 预算 | 实测 | 门槛位置 |
|---|---|---|---|
| `GET /articles?limit=50`（10 万篇，100 次） | p95 ≤ 200 ms | p50 **70.1 ms** / p95 **85.4 ms** | `TestAPILatency100k` |
| 进程 RSS（同上） | ≤ 256 MiB | **28 MiB** | `TestAPILatency100k` |
| 抓取入库（100 篇） | ≥ 50 篇/秒 | **2793 篇/秒** | `TestFetchThroughput100` |
| `GET /articles?q=...`（10 万篇，50 次） | p95 ≤ 200 ms | p50 **0.60 ms** / p95 **0.67 ms** | `TestAPILatency100k` |
| Readability 抽取 | 记录趋势 | **0.68 ms/op**，272 KB/op | `BenchmarkReadabilityExtract` |
| 解析 1000 篇 Feed | 记录趋势 | **23.9 ms**，29.5 MB allocs | `BenchmarkParse1000Items` |
| 批量入库 vs 逐篇 | 批量显著更快 | **3822 /s vs 374 /s** | `BenchmarkIngestBatch50` / `BenchmarkIngestPerArticle50` |
| 10 万篇列表（含 5 万状态行） | 记录趋势 | keyset **130.8 ms** vs offset **190.6 ms** | `BenchmarkListArticles100k` / `BenchmarkListArticlesOffsetBaseline` |

复现：

```sh
RUN_PERF=1 go test ./internal/server -run 'TestFetchThroughput100|TestAPILatency100k' -v
RUN_PERF=1 go test ./internal/store -run TestMemoryCeiling100k -v
go test ./internal/feed -bench BenchmarkParse1000Items -benchmem -benchtime=5x
go test ./internal/store -bench 'BenchmarkIngest|BenchmarkList' -benchmem -benchtime=3x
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

**测试**：`TestArticleCursorPagination`、`BenchmarkListArticles100k`、`TestAPILatency100k`。

## 5. 优化 4：长轮询不持有事务

**问题**：长轮询如果包住数据库事务等待，会阻塞 SQLite 单写者。

**修复**：查询 → 注册通知 → 复查 → 等待；变更提交后 `Notifier.Notify`；超时返回空 200。测试 `TestLongPollWakesOnChange` 验证 100 ms 内被唤醒。

## 6. 内存

`TestMemoryCeiling100k` 在 10 万篇文章上：

```text
heap_alloc=0 MiB heap_sys=7 MiB articles=100000
```

API 门槛测试进程 RSS：

```text
api_list_100k p50=70.1ms p95=85.4ms samples=100 articles=100000 rss_mib=28
api_search_100k p50=0.60ms p95=0.67ms samples=50
```

说明：SQLite 页缓存/OS 缓存不计入 Go heap；28 MiB 是测试进程 RSS，真正部署时 RSS 会随 SQLite 页缓存增长，预算 256 MiB 留了足够余量。

## 7. 未达成的性能事项

- 没有做公网抓取基准；`httptest` 不包含 DNS/TLS/RTT。真实吞吐取决于上游和网络。
- 没有做 1000 并发 API 压测；Phase 0 目标是单用户纵切。
- `go test -race` 在本环境不可用（缺少 gcc/CGO）。CI 需补：

```sh
CGO_ENABLED=1 go test -race ./...
```

- 图片下载是懒加载；首次访问有网络延迟，未计入 API p95。
- 变更表尚未自动清理；10 万级变更流需要 Phase 1 的保留任务。

## 8. 优化记录格式

后续每次性能改动请追加：

```text
日期 / 变更 / 基线 / 优化后 / 复现命令 / 测试
```

本次记录：2026-12-15，Phase 0 首版。
