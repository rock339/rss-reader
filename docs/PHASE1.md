# Phase 1：离线 outbox、变更清理、bootstrap 分页与多用户隔离

> 状态：已实现并通过本文件验收。  
> 约束：Phase 0 的门槛继续有效；不提交、不推送；Web 按 `frontend-ui-spec.md` 的 `--ds-*` 规范。

## 1. 范围

| 能力 | 状态 | 关键实现 |
|---|---|---|
| Web 离线 outbox | 已实现 | `web/src/outbox.js`、`web/src/App.vue` |
| 断网写、恢复按序重放 | 已实现 | `replay()` 顺序发送；失败即停；terminal 404/410 丢弃 |
| 冲突按服务端到达顺序 | 已实现 | 每操作独立 `mutation_id` + `Idempotency-Key`；服务端响应覆盖本地 |
| 变更表自动清理 | 已实现 | `Store.CleanupChanges` + `maintenance` goroutine |
| bootstrap 分页 | 已实现 | `sync_snapshots` + cursor + 10 分钟 TTL |
| 多用户隔离回归 | 已实现 | 文章、assets、jobs、subscriptions 全覆盖 |
| Web UI 规范 | 已实现 | 全量 `--ds-*`、无渐变/玻璃/3D、56px 顶栏、240px 侧栏 |

## 2. Web 离线 outbox

### 2.1 数据

`web/src/outbox.js` 用 `localStorage` 保存一个小队列（键 `rss-reader-outbox-v1`）：

```text
{ id, article_id, patch, created_at, attempts, next_attempt_at, state, last_error }
```

选择 localStorage 的原因：Phase 1 队列通常只有个位数到几十条；无需引入第三方 IndexedDB 封装。若队列超过 5 MiB 或需要二进制附件，再迁移到 IndexedDB（规格已留出）。

### 2.2 写入

- 点击已读/收藏：立即更新本地 UI，置 `pending_read` / `pending_starred`，入队。
- 同一文章、同一字段、状态仍为 `pending`：合并为最新意图，**生成新的 `mutation_id`**。
- 已在 `sending` 的操作不合并，追加到队尾；同实体保证 FIFO。
- 页面刷新/重开：从 localStorage 恢复队列；`sending` 状态不会持久化（发送在内存中），恢复后仍是 `pending`。

### 2.3 重放

`replay(queue, send)`：

1. 按 `created_at`、`id` 排序。
2. 取最早 `pending` 且 `next_attempt_at <= now` 的操作。
3. `PATCH /articles/{id}/state`，带 `mutation_id` 与 `Idempotency-Key`。
4. 成功：用服务端响应覆盖本地状态，删除该操作，继续。
5. 404/410/`idempotency_key_reused`：丢弃该操作，继续。
6. 401：停止（保留队列，等待重新登录）。
7. 其他错误：记录 `attempts`、`next_attempt_at`（1s 起指数退避，cap 5 分钟），停止本轮，避免后一个操作越过前一个意图。

触发时机：登录后、`online` 事件、每 10 秒、手动刷新前、页面恢复可见时。

### 2.4 冲突

- 服务端状态写入是“按到达顺序”的 last-writer-wins；客户端不做时间戳裁决。
- 每个 outbox 操作是独立意图；成功后以服务端响应为准。
- 队列清空后重新拉取列表，收敛其他设备造成的差异。
- 同步拉取不会覆盖仍有 `pending_*` 的文章字段（`mergeServerArticles`）。

### 2.5 测试

```sh
cd web && npm test
```

8 个 Node 测试覆盖：合并、发送中不合并、排序、ack、退避、持久化、失败停止、404 丢弃、401 停止。

浏览器断网复现（headless Chrome，`page.setOfflineMode(true)`）：

1. 在线把 First 设为收藏、Second 取消收藏，刷新。
2. 断网：点击 First 取消收藏、Second 收藏。
3. 结果：队列 2 条、页面出现“待同步”；恢复网络后队列清零。
4. 服务端最终：First 未收藏、Second 收藏，顺序与点击顺序一致。

## 3. 变更表自动清理

`Store.CleanupChanges(retention)`：

1. 删除 `sync_changes.changed_at < now - retention` 的行。
2. 将每个用户的 `oldest_retained_seq` 设为 `MIN(seq)`；若无行则设为 `next_seq`。
3. 删除过期 `sync_snapshots`、过期 `idempotency_keys`、7 天前完成的 jobs。

服务端 `maintenance` goroutine 在启动时执行一次，之后按 `CleanupInterval` 周期执行：

| 参数 | 环境变量 | 默认 |
|---|---|---|
| `-change-retention` | `RSS_CHANGE_RETENTION` | `720h`（30 天） |
| `-cleanup-interval` | `RSS_CLEANUP_INTERVAL` | `1h` |

测试：`TestCleanupChangesRetention`：旧变更被删、`oldest_retained_seq` 前移、旧 `since_seq` 返回 `ErrSyncReset`、近期变更仍可取。

## 4. Bootstrap 分页

`GET /sync/bootstrap`：

1. 首次调用创建 `sync_snapshots` 行，记录 `seq`、`created_at`、`expires_at = now + 10m`。
2. 返回第一页（100 篇）+ folders/subscriptions + `next_cursor`。
3. 后续带 `snapshot_id` + `cursor` 翻页；只返回 `articles.updated_at <= snapshot.created_at` 的文章，避免快照后更新混入。
4. 快照过期或不存在 -> `410 snapshot_expired`。
5. 快照后的新变化通过 `sync/changes?since_seq=<snapshot.seq>` 补齐。

测试：

- `TestBootstrapPagination`：250 篇分 3 页，无重复/遗漏，过期后 `ErrSnapshotExpired`。
- `TestBootstrapPaginationAPI`：120 篇分页 + `410 snapshot_expired`。

已知取舍：Phase 1 快照分页返回**全部可见文章**，暂未按 `per_feed`/`unread_per_feed` 截断；这保证不丢文章，后续可按需加 cap。快照表与文章同库，10 分钟 TTL 由清理任务回收。

## 5. 多用户隔离

### 5.1 修复点

- `assets` 从匿名/可选鉴权改为**必须登录**；`AssetForServe(userID, assetID)` 校验该用户对至少一篇引用该资源的文章可见。
- `jobs` 查询按 `(id, user_id)`；`CreateJob` 写入 `user_id`。
- 文章详情、状态写入、文章媒体列表继续按订阅/收藏可见性校验。
- 文件夹/订阅查询按 `user_id` 过滤。

### 5.2 回归测试

`TestMultiUserIsolation`：

| 检查 | B 用户期望 |
|---|---|
| `GET /articles/{A}` | 404 |
| `GET /articles?subscription_id=A` | 200，空列表，不含 A 文章 |
| `PATCH /articles/{A}/state` | 404 |
| `GET /articles/{A}/assets` | 404 |
| `GET /assets/{A}` | 404 |
| `GET /jobs/{A}` | 404 |
| `GET /subscriptions/{A}` | 404 |
| `DELETE /subscriptions/{A}` | 404 |
| A 自己访问 asset/job | 200 |

## 6. Web UI 规范（frontend-ui-spec）

- 全部颜色、间距、字号、圆角、尺寸、动效通过 `--ds-*` 变量；组件规则不写十六进制颜色/任意间距/任意圆角。
- 无 `backdrop-filter`、无装饰性渐变、无 `perspective/rotateX/rotateY/translateZ`、无纯黑背景。
- 顶栏 `56px`（40px 控件 + 8px×2），控件高 `40px`，命中区 `44px`。
- 侧栏桌面 `240px`，行高 `44px`，左右留白 `16px`，组内 `4px`、组间 `24px`。
- 移动端侧栏为 `260px` 抽屉；文章详情为全屏层，带“返回列表”。
- 浅色/深色主题只通过 `[data-theme]` 覆盖变量；深色主文字 `#E6E8EC`、背景 `#121418`。
- 焦点可见 `2px` 强调色 outline；`prefers-reduced-motion: reduce` 将时长归零。
- 数字使用 `--ds-font-mono` + `tabular-nums`。

验收扫描：

```sh
grep -nE 'backdrop-filter|gradient|perspective|rotateX|rotateY|translateZ' web/src/style.css
grep -nE '(padding|margin|gap):[^;]*[0-9]+px' web/src/style.css | grep -v 'var(--ds'
```

期望：第一条无输出；第二条仅变量定义/媒体查询，无组件硬编码间距。

headless Chrome 实测（1280×800 / 375×812）：

- 桌面顶栏 `56px`、侧栏 `240px`。
- 移动端菜单可见，抽屉 `260px` 且可打开。
- 顶栏 `backdrop-filter` 为 `none`。
- `--ds-space-4` 计算为 `16px`。
- 移动端点击文章打开全屏阅读层，“返回列表”可关闭。
- 深浅主题切换后颜色与背景按变量变化。

## 7. 验收门禁

```sh
./scripts/test.sh   # web outbox + go test -short + vet + golangci-lint
./scripts/perf.sh   # RUN_PERF=1 性能门槛
./scripts/bench.sh  # 解析/入库/列表基准
```

当前实测：

| 指标 | 预算 | 实测 |
|---|---|---|
| API 列表 p95（10 万篇） | ≤ 200 ms | 85.4 ms（p50 70.1 ms） |
| RSS | ≤ 256 MiB | 28 MiB |
| 抓取入库（100 篇） | ≥ 50 篇/秒 | 2793 篇/秒 |
| Web outbox 单测 | 全绿 | 8/8 |
| Go 单测 / vet / lint | 全绿 | 通过 / 0 issue |

## 8. 已知取舍

- outbox 使用 localStorage；队列很大时迁移 IndexedDB。
- bootstrap 尚未按 `per_feed` 截断；先保证完整性。
- assets 需要登录，匿名公开资源被收紧；这是多租户隔离的刻意选择。
- `go test -race` 本环境缺 gcc/CGO；CI 需补。
- 媒体仍是 URL 占位 hash，不是字节级内容寻址；Phase 2 处理。
