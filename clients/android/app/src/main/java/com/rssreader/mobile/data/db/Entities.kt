package com.rssreader.mobile.data.db

import androidx.room.Entity
import androidx.room.PrimaryKey

@Entity(tableName = "articles")
data class ArticleEntity(
    @PrimaryKey val id: String,
    val subscriptionId: String?,
    val folderId: String?,
    val title: String,
    val author: String,
    val url: String,
    val publishedAt: Long,
    val fetchedAt: Long,
    val summary: String,
    val isRead: Boolean,
    val isStarred: Boolean,
    val stateVersion: Int,
    val contentVersion: Int,
    val hasAssets: Boolean
)

/** Article body cached for offline reading; html is sanitized by the server. */
@Entity(tableName = "bodies")
data class BodyEntity(
    @PrimaryKey val articleId: String,
    val html: String,
    val text: String,
    val contentEtag: String,
    val fulltextStatus: String,
    val contentVersion: Int,
    val cachedAt: Long
)

@Entity(tableName = "subscriptions")
data class SubscriptionEntity(
    @PrimaryKey val id: String,
    val sourceId: String,
    val folderId: String?,
    val title: String,
    val url: String,
    val unreadCount: Int,
    val paused: Boolean,
    val websubStatus: String?
)

@Entity(tableName = "folders")
data class FolderEntity(
    @PrimaryKey val id: String,
    val name: String,
    val position: Int
)

/**
 * One offline mutation, keyed by its client-generated mutation id. The id is
 * also used as the Idempotency-Key so a retry after a lost response cannot
 * apply twice.
 */
@Entity(tableName = "pending_ops")
data class PendingOpEntity(
    @PrimaryKey val id: String,
    val articleId: String,
    val isRead: Boolean?,
    val isStarred: Boolean?,
    val createdAt: Long,
    val attempts: Int,
    val nextAttemptAt: Long,
    val lastError: String
)

@Entity(tableName = "sync_meta")
data class MetaEntity(
    @PrimaryKey val key: String,
    val value: String
)

/** Bootstrap staging area; promoted atomically once every page arrived. */
@Entity(tableName = "staging_articles")
data class StagingArticleEntity(
    @PrimaryKey val id: String,
    val subscriptionId: String?,
    val folderId: String?,
    val title: String,
    val author: String,
    val url: String,
    val publishedAt: Long,
    val fetchedAt: Long,
    val summary: String,
    val isRead: Boolean,
    val isStarred: Boolean,
    val stateVersion: Int,
    val contentVersion: Int,
    val hasAssets: Boolean
)

fun StagingArticleEntity.toArticle(): ArticleEntity = ArticleEntity(
    id = id,
    subscriptionId = subscriptionId,
    folderId = folderId,
    title = title,
    author = author,
    url = url,
    publishedAt = publishedAt,
    fetchedAt = fetchedAt,
    summary = summary,
    isRead = isRead,
    isStarred = isStarred,
    stateVersion = stateVersion,
    contentVersion = contentVersion,
    hasAssets = hasAssets
)
