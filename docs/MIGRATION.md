# 从 FreshRSS / OPML 迁移

## 1. OPML（推荐先做）

入口：

- Web：订阅输入框只支持单条；批量用 API。
- API：

```sh
curl -sS -X POST http://127.0.0.1:8080/api/v1/subscriptions/import \
  -H "Authorization: Bearer $TOKEN" \
  -F "file=@freshrss.opml" -F "folder_id="
```

支持：

- `outline` 嵌套文件夹；
- `xmlUrl` 订阅；
- 同 URL 去重；最多 1000 条；
- 文件夹名与订阅标题。

**OPML 不包含已读/收藏状态**，这是格式边界，不是实现遗漏。

## 2. FreshRSS SQLite

FreshRSS 的 OPML 只有订阅；若需要已读/收藏，使用：

```sh
go run ./cmd/rss-import \
  -db ./data/rss.db \
  -data ./data \
  -email admin@example.com \
  -freshrss /path/to/freshrss/data/users/<user>/db.sqlite \
  -fetch=true
```

输出 JSON 统计：

```json
{"folders":3,"subscriptions":42,"fetched":1200,"read":800,"starred":12,"unmatched":40,"skipped_states":0}
```

### 2.1 会迁移

| 项 | 说明 |
|---|---|
| 文件夹 | `category` -> folders；重名复用 |
| 订阅 | `feed.url` / `feed.name` / `feed.category` |
| 已读 | `entry.is_read=1`，按 GUID 精确匹配 |
| 收藏 | `entry.is_favorite=1`，按 GUID 精确匹配 |

### 2.2 边界

- **必须先抓取**：`-fetch=true` 才会把 Feed 文章入库并按 GUID 匹配；`-fetch=false` 只导订阅，`skipped_states` 统计了未迁移状态。
- **只匹配确切 GUID**：FreshRSS 的 GUID 策略与本站不同（link/标题/内容 hash）时，匹配不到会计入 `unmatched`。不会按标题模糊匹配，避免误标。
- **只迁移当前 Feed 窗口内的文章**：FreshRSS 历史条目如果已不在 Feed 中，本站没有对应文章，无法迁移已读；不会伪造文章。
- **标签/智能分类/分享/社交状态不迁移**：FreshRSS 的 tag/label 与本站 labels 不是一一对应，Phase 4 不映射。
- **MySQL/PostgreSQL 版 FreshRSS** 需先导出为 SQLite（或自行改查询），当前 CLI 只读 SQLite。
- **密码/用户**：目标用户必须存在；若不存在，CLI 会按 `-password`/`RSS_ADMIN_PASSWORD` 创建管理员。迁移前建议先备份。
- **运行中执行**：`FetchSource` 会写 DB/媒体；建议停服务或在维护窗口执行，避免与调度器并发抓同一源。

### 2.3 测试

`TestFreshRSSImportFoldersFeedsAndState` 使用 Fake FreshRSS SQLite + mock feed 验证：

- 1 个文件夹、1 个订阅；
- 已读 + 收藏状态迁移；
- 文章正文来自抓取；
- 统计 `read=1, starred=1, unmatched=0`。

真实 FreshRSS 实例的 schema/编码差异尚未在测试环境验证，已在交付清单标记。

## 3. 迁移后检查

```sh
curl -sS http://127.0.0.1:8080/api/v1/subscriptions -H "Authorization: Bearer $TOKEN"
curl -sS "http://127.0.0.1:8080/api/v1/articles?state=starred&limit=10" -H "Authorization: Bearer $TOKEN"
```

- `unmatched` 较大时：确认 FreshRSS 的 GUID 策略；可在 FreshRSS 导出前统一 unicity 策略，或接受已读不迁移。
- 重复执行是幂等的：订阅已存在会跳过；已读/收藏会重复设置但不产生重复文章。
EOF