package com.rssreader.mobile.data

import com.rssreader.mobile.data.db.ArticleEntity
import com.rssreader.mobile.data.db.BodyEntity
import com.rssreader.mobile.data.db.FolderEntity
import com.rssreader.mobile.data.db.StagingArticleEntity
import com.rssreader.mobile.data.db.SubscriptionEntity
import java.time.Instant
import java.time.OffsetDateTime

/**
 * Pure mapping/merge rules for the sync protocol. Kept separate from Room so
 * the conflict policy can be unit tested without an emulator.
 *
 * Conflict policy: a local pending mutation wins over an incoming server state
 * until the outbox acknowledges it; otherwise the server (last arrival) wins.
 */
object SyncEngine {

    fun parseTimestamp(iso: String?): Long {
        if (iso.isNullOrBlank()) return 0L
        return runCatching { Instant.parse(iso).toEpochMilli() }
            .getOrElse {
                runCatching { OffsetDateTime.parse(iso).toInstant().toEpochMilli() }
                    .getOrDefault(0L)
            }
    }

    fun articleFrom(dto: ArticleSummaryDto, existing: ArticleEntity?): ArticleEntity {
        val published = parseTimestamp(dto.publishedAt)
        val fetched = parseTimestamp(dto.fetchedAt)
        return ArticleEntity(
            id = dto.id,
            subscriptionId = dto.subscriptionId ?: existing?.subscriptionId,
            folderId = dto.folderId ?: existing?.folderId,
            title = dto.title.ifBlank { existing?.title ?: "" },
            author = dto.author.ifBlank { existing?.author ?: "" },
            url = dto.url.ifBlank { existing?.url ?: "" },
            publishedAt = published.takeIf { it > 0 } ?: existing?.publishedAt ?: fetched,
            fetchedAt = fetched.takeIf { it > 0 } ?: existing?.fetchedAt ?: 0L,
            summary = dto.summary,
            isRead = dto.isRead,
            isStarred = dto.isStarred,
            stateVersion = dto.stateVersion,
            contentVersion = dto.contentVersion,
            hasAssets = dto.hasAssets
        )
    }

    /** Article detail responses carry the same summary fields plus the body. */
    fun articleFrom(dto: ArticleDto, existing: ArticleEntity?): ArticleEntity = articleFrom(
        ArticleSummaryDto(
            id = dto.id,
            subscriptionId = dto.subscriptionId,
            folderId = dto.folderId,
            title = dto.title,
            author = dto.author,
            url = dto.url,
            publishedAt = dto.publishedAt,
            fetchedAt = dto.fetchedAt,
            summary = dto.summary,
            isRead = dto.isRead,
            isStarred = dto.isStarred,
            stateVersion = dto.stateVersion,
            contentVersion = dto.contentVersion,
            hasAssets = dto.hasAssets
        ),
        existing
    )

    fun stagingFrom(dto: ArticleSummaryDto): StagingArticleEntity {
        val published = parseTimestamp(dto.publishedAt)
        val fetched = parseTimestamp(dto.fetchedAt)
        return StagingArticleEntity(
            id = dto.id,
            subscriptionId = dto.subscriptionId,
            folderId = dto.folderId,
            title = dto.title,
            author = dto.author,
            url = dto.url,
            publishedAt = published.takeIf { it > 0 } ?: fetched,
            fetchedAt = fetched,
            summary = dto.summary,
            isRead = dto.isRead,
            isStarred = dto.isStarred,
            stateVersion = dto.stateVersion,
            contentVersion = dto.contentVersion,
            hasAssets = dto.hasAssets
        )
    }

    fun subscriptionFrom(dto: SubscriptionDto, existing: SubscriptionEntity?): SubscriptionEntity =
        SubscriptionEntity(
            id = dto.id,
            sourceId = dto.sourceId.ifBlank { existing?.sourceId ?: "" },
            folderId = dto.folderId,
            title = dto.title.ifBlank { existing?.title ?: dto.url },
            url = dto.url.ifBlank { existing?.url ?: "" },
            unreadCount = dto.unreadCount,
            paused = dto.paused,
            websubStatus = dto.websubStatus
        )

    fun folderFrom(dto: FolderDto): FolderEntity =
        FolderEntity(id = dto.id, name = dto.name, position = dto.position)

    /** Applies one article change; returns null when the server says "deleted". */
    fun applyArticleChange(
        change: ChangeDto,
        existing: ArticleEntity?,
        hasPending: Boolean
    ): ArticleEntity? {
        if (change.op == "delete") return null
        val dto = change.article ?: return existing
        val merged = articleFrom(dto, existing)
        return if (hasPending && existing != null) {
            // Keep the optimistic local flags until the outbox is acknowledged.
            merged.copy(
                isRead = existing.isRead,
                isStarred = existing.isStarred,
                stateVersion = existing.stateVersion
            )
        } else {
            merged
        }
    }

    /** Applies an article_state change; returns null when it must be ignored. */
    fun applyStateChange(
        state: ArticleStateDto,
        existing: ArticleEntity?,
        hasPending: Boolean
    ): ArticleEntity? {
        if (existing == null || hasPending) return null
        return existing.copy(
            isRead = state.isRead,
            isStarred = state.isStarred,
            stateVersion = state.version
        )
    }

    /** Body cache entry built from the article detail response. */
    fun bodyFrom(dto: ArticleDto, now: Long): BodyEntity = BodyEntity(
        articleId = dto.id,
        html = dto.contentHtml,
        text = dto.contentText,
        contentEtag = dto.contentEtag,
        fulltextStatus = dto.fulltextStatus,
        contentVersion = dto.contentVersion,
        cachedAt = now
    )

    /** A cached body is usable offline while its content version still matches. */
    fun bodyNeedsRefresh(article: ArticleEntity, body: BodyEntity?): Boolean {
        if (body == null || body.html.isBlank()) return true
        return body.contentVersion != article.contentVersion
    }
}
