package com.rssreader.mobile.data

import androidx.room.withTransaction
import com.rssreader.mobile.data.db.AppDatabase
import com.rssreader.mobile.data.db.ArticleEntity
import com.rssreader.mobile.data.db.BodyEntity
import com.rssreader.mobile.data.db.MetaEntity
import com.rssreader.mobile.data.db.PendingOpEntity
import com.rssreader.mobile.data.db.toArticle
import java.util.UUID

data class ArticleDetail(
    val article: ArticleEntity?,
    val body: BodyEntity?
)

/**
 * Owns the offline-first read path: bootstrap snapshot -> incremental changes,
 * local cache reads, outbox replay and body/image prefetch.
 */
class SyncRepository(
    private val db: AppDatabase,
    private val api: ApiClient,
    private val images: ArticleImageCache
) {
    private val dao = db.dao()

    suspend fun bootstrap() {
        dao.clearStaging()
        var snapshotId: String? = null
        var cursor: String? = null
        var seq = 0L
        var subscriptions = emptyList<com.rssreader.mobile.data.db.SubscriptionEntity>()
        var folders = emptyList<com.rssreader.mobile.data.db.FolderEntity>()
        while (true) {
            val page = api.bootstrap(snapshotId, cursor)
            if (snapshotId == null) {
                snapshotId = page.snapshotId
                seq = page.seq
                subscriptions = page.subscriptions.map { SyncEngine.subscriptionFrom(it, null) }
                folders = page.folders.map { SyncEngine.folderFrom(it) }
            }
            dao.stageArticles(page.articles.map { SyncEngine.stagingFrom(it) })
            cursor = page.nextCursor
            if (cursor == null) break
        }
        val snapshot = snapshotId ?: return
        db.withTransaction {
            val pending = dao.pendingOps().associateBy { it.articleId }
            val staged = dao.stagedArticles().map { stagedArticle ->
                val base = stagedArticle.toArticle()
                val op = pending[stagedArticle.id] ?: return@map base
                base.copy(
                    isRead = op.isRead ?: base.isRead,
                    isStarred = op.isStarred ?: base.isStarred
                )
            }
            dao.clearArticles()
            dao.upsertArticles(staged)
            dao.clearSubscriptions()
            dao.upsertSubscriptions(subscriptions)
            dao.clearFolders()
            dao.upsertFolders(folders)
            dao.clearStaging()
            dao.pruneBodies()
            dao.putMeta(MetaEntity(KEY_SINCE, seq.toString()))
            dao.putMeta(MetaEntity(KEY_SNAPSHOT, snapshot))
        }
    }

    /** Pulls every pending page of changes; returns the number of applied changes. */
    suspend fun pullChanges(waitSeconds: Int = 0): Int {
        var applied = 0
        while (true) {
            val since = dao.meta(KEY_SINCE)?.toLongOrNull() ?: 0L
            val page = try {
                api.changes(since, limit = 500, waitSeconds = waitSeconds)
            } catch (e: ApiException) {
                if (e.status == 410 && e.code == "sync_reset_required") {
                    bootstrap()
                    applied += 1
                    continue
                }
                throw e
            }
            applyChanges(page)
            applied += page.changes.size
            if (!page.hasMore) break
        }
        return applied
    }

    private suspend fun applyChanges(page: ChangePageDto) {
        db.withTransaction {
            val pendingIds = dao.pendingArticleIds().toSet()
            for (change in page.changes) {
                when (change.type) {
                    "article" -> {
                        val existing = dao.article(change.id)
                        val merged = SyncEngine.applyArticleChange(change, existing, pendingIds.contains(change.id))
                        if (merged == null) dao.deleteArticle(change.id) else dao.upsertArticle(merged)
                    }
                    "article_state" -> {
                        val state = change.state ?: continue
                        val existing = dao.article(state.articleId)
                        SyncEngine.applyStateChange(state, existing, pendingIds.contains(state.articleId))
                            ?.let { dao.upsertArticle(it) }
                    }
                    "bulk_article_state" -> {
                        val bulk = change.bulk ?: continue
                        bulk.folderId?.let { dao.markFolderRead(it) }
                        bulk.subscriptionId?.let { dao.markSubscriptionRead(it) }
                    }
                    "subscription" -> {
                        if (change.op == "delete") {
                            dao.deleteSubscription(change.id)
                        } else {
                            change.subscription?.let {
                                dao.upsertSubscription(SyncEngine.subscriptionFrom(it, dao.subscription(change.id)))
                            }
                        }
                    }
                    "folder" -> {
                        if (change.op == "delete") {
                            dao.deleteFolder(change.id)
                        } else {
                            change.folder?.let { dao.upsertFolder(SyncEngine.folderFrom(it)) }
                        }
                    }
                }
            }
            dao.putMeta(MetaEntity(KEY_SINCE, page.nextSeq.toString()))
        }
    }

    suspend fun sync(waitSeconds: Int = 0) {
        flushOutbox()
        pullChanges(waitSeconds)
    }

    suspend fun flushOutbox(): Outbox.FlushResult {
        val queue = dao.pendingOps().map { it.toMutation() }
        if (queue.isEmpty()) return Outbox.FlushResult(emptyList(), emptyList(), emptyList(), false)
        val result = Outbox.flush(queue) { op ->
            val state = api.patchState(op.articleId, op.id, op.isRead, op.isStarred)
            applyServerState(op.articleId, state)
        }
        db.withTransaction {
            val keep = result.queue.map { it.id }.toSet()
            dao.pendingOps().filterNot { it.id in keep }.forEach { dao.deletePending(it.id) }
            result.queue.forEach { dao.upsertPending(it.toEntity()) }
        }
        return result
    }

    private suspend fun applyServerState(articleId: String, state: ArticleStateDto) {
        if (dao.article(articleId) == null) return
        dao.updateState(articleId, state.isRead, state.isStarred, state.version)
    }

    /** Optimistic local mutation + durable outbox row. */
    suspend fun enqueueState(articleId: String, isRead: Boolean?, isStarred: Boolean?): Int {
        val queue = dao.pendingOps().map { it.toMutation() }
        val updated = Outbox.enqueue(
            queue = queue,
            articleId = articleId,
            isRead = isRead,
            isStarred = isStarred,
            now = System.currentTimeMillis(),
            id = UUID.randomUUID().toString()
        )
        db.withTransaction {
            dao.clearPending()
            updated.forEach { dao.upsertPending(it.toEntity()) }
            val current = dao.article(articleId)
            if (current != null) {
                dao.updateState(
                    id = articleId,
                    isRead = isRead ?: current.isRead,
                    isStarred = isStarred ?: current.isStarred,
                    version = current.stateVersion
                )
            }
        }
        return updated.size
    }

    suspend fun localArticles(
        subscriptionId: String?,
        folderId: String?,
        state: String,
        query: String
    ): List<ArticleEntity> = dao.queryArticles(
        subscriptionId = subscriptionId,
        folderId = folderId,
        state = state,
        q = query.trim()
    )

    suspend fun pendingCount(): Int = dao.pendingCount()

    suspend fun unreadCount(): Int = dao.unreadCount()

    suspend fun subscriptions() = dao.subscriptions()

    suspend fun folders() = dao.folders()

    /**
     * Loads an article body, preferring the cache. Network failures fall back to
     * cached content; when nothing is cached the error is propagated.
     */
    suspend fun detail(articleId: String, allowNetwork: Boolean = true): ArticleDetail {
        var article = dao.article(articleId)
        var body = dao.body(articleId)
        if (!allowNetwork) return ArticleDetail(article, body)
        try {
            val dto = api.articleIfChanged(articleId, body?.contentEtag)
            if (dto != null) {
                article = SyncEngine.articleFrom(dto, article)
                dao.upsertArticle(article)
                body = SyncEngine.bodyFrom(dto, System.currentTimeMillis())
                dao.upsertBody(body)
                prefetchImages(body.html)
            }
        } catch (e: Exception) {
            if (article == null || body == null) throw e
        }
        return ArticleDetail(article, body)
    }

    /** Warms the body cache for the newest articles so airplane mode still reads. */
    suspend fun prefetchBodies(limit: Int = 15) {
        val articles = dao.queryArticles(null, null, "all", "", 200).take(limit)
        for (article in articles) {
            val body = dao.body(article.id)
            if (!SyncEngine.bodyNeedsRefresh(article, body)) continue
            runCatching { detail(article.id) }.getOrElse { return }
        }
    }

    suspend fun prefetchImages(html: String) {
        val pattern = Regex("""src\s*=\s*["']([^"']+)["']""", RegexOption.IGNORE_CASE)
        pattern.findAll(html).map { it.groupValues[1] }
            .filter { it.contains("/api/v1/assets/") }
            .take(20)
            .forEach { runCatching { images.ensureCached(it) } }
    }

    suspend fun searchRemote(query: String): List<ArticleEntity> {
        val page = api.articles(state = "all", query = query, limit = 100)
        val mapped = page.items.map { dto ->
            SyncEngine.articleFrom(dto, dao.article(dto.id))
        }
        dao.upsertArticles(mapped)
        return mapped
    }

    suspend fun addSubscription(url: String) {
        api.createSubscription(url)
        runCatching { pullChanges() }
    }

    suspend fun requestFulltext(articleId: String): JobDto = api.requestFulltext(articleId)

    suspend fun awaitJob(jobId: String, timeoutMs: Long = 60_000): JobDto {
        val deadline = System.currentTimeMillis() + timeoutMs
        var job = api.job(jobId)
        while (job.status != "done" && job.status != "failed" && job.status != "dead") {
            if (System.currentTimeMillis() > deadline) {
                throw ApiException(0, "job_timeout", "全文抓取超时")
            }
            kotlinx.coroutines.delay(700)
            job = api.job(jobId)
        }
        return job
    }

    suspend fun cachedImage(pathOrUrl: String) = images.cachedFile(pathOrUrl)

    suspend fun ensureImage(pathOrUrl: String) = images.ensureCached(pathOrUrl)

    companion object {
        const val KEY_SINCE = "since_seq"
        const val KEY_SNAPSHOT = "snapshot_id"
    }
}

fun PendingOpEntity.toMutation(): PendingMutation = PendingMutation(
    id = id,
    articleId = articleId,
    isRead = isRead,
    isStarred = isStarred,
    createdAt = createdAt,
    attempts = attempts,
    nextAttemptAt = nextAttemptAt,
    lastError = lastError
)

fun PendingMutation.toEntity(): PendingOpEntity = PendingOpEntity(
    id = id,
    articleId = articleId,
    isRead = isRead,
    isStarred = isStarred,
    createdAt = createdAt,
    attempts = attempts,
    nextAttemptAt = nextAttemptAt,
    lastError = lastError
)
