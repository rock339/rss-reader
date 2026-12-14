# 文档索引

项目入口见 [README](../README.md)；版本与变更见 [VERSION](../VERSION)、[CHANGELOG](../CHANGELOG.md)。

## 发布与交付

| 文档 | 内容 |
|---|---|
| [API.md](API.md) | **HTTP API 参考**：认证、错误码、分页、幂等、账户与管理端点、curl 示例 |
| [RELEASE-NOTES-v0.1.0.md](RELEASE-NOTES-v0.1.0.md) | v0.1.0 发布范围、验证方式与未验证项 |
| [DELIVERY.md](DELIVERY.md) | 交付清单：已实现、已验证证据、未验证项与剩余风险 |
| [MIGRATION.md](MIGRATION.md) | 从 OPML / FreshRSS SQLite 迁移的做法与边界 |

## 阶段设计与验收

| 文档 | 内容 |
|---|---|
| [PHASE0.md](PHASE0.md) | 单用户纵切：任务拆分、`/api/v1` 契约、同步与抓取基础、验收用例 |
| [PHASE1.md](PHASE1.md) | 离线 outbox、`sync_changes` 清理、bootstrap 分页、多用户隔离 |
| [PHASE2.md](PHASE2.md) | 全文抓取、WebSub、FTS5 搜索、Web 端接线 |
| [PHASE3.md](PHASE3.md) | 安全硬化（secret 加密、限流、审计）、GReader 最小兼容、全量回归 |

## 性能

| 文档 | 内容 |
|---|---|
| [PERFORMANCE.md](PERFORMANCE.md) | 验收预算与实测数字、四项优化记录、内存与未达成的性能事项 |

## 质量与排查

| 文档 | 内容 |
|---|---|
| [BUGS.md](BUGS.md) | Bug 的可复现失败模式、根因与对应测试 |

## 移动端环境评估

| 文档 | 内容 |
|---|---|
| [IOS-ENV.md](IOS-ENV.md) | iOS 原生环境评估与后续进展（已建工程，未编译） |
| [ANDROID-ENV.md](ANDROID-ENV.md) | Android 原生环境评估与后续进展（已建工程并构建通过） |

## 部署

| 文档 | 内容 |
|---|---|
| [deploy/README.md](../deploy/README.md) | Docker Compose、systemd、反向代理、备份与恢复、构建说明 |

## 阅读顺序建议

1. 新读者：[README](../README.md) → 本索引 → [RELEASE-NOTES-v0.1.0.md](RELEASE-NOTES-v0.1.0.md)
2. 接手开发：[PHASE0.md](PHASE0.md) → [PHASE1.md](PHASE1.md) → [PHASE2.md](PHASE2.md) → [PHASE3.md](PHASE3.md) → [BUGS.md](BUGS.md)
3. 运维部署：[deploy/README.md](../deploy/README.md) → [PERFORMANCE.md](PERFORMANCE.md)（容量参考）
4. 从 FreshRSS 迁移：[MIGRATION.md](MIGRATION.md) → [DELIVERY.md](DELIVERY.md) 的剩余风险
