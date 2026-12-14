package com.rssreader.mobile.data

import kotlinx.serialization.SerialName
import kotlinx.serialization.Serializable
import kotlinx.serialization.json.JsonElement

// Wire models mirroring the /api/v1 contract implemented by internal/server.
// Unknown fields are ignored so adding server fields never breaks old clients.

@Serializable
data class TokenRequest(
    val email: String,
    val password: String,
    val name: String
)

@Serializable
data class TokenResponse(
    val token: String,
    @SerialName("token_id") val tokenId: String,
    @SerialName("expires_at") val expiresAt: String? = null
)

@Serializable
data class UserDto(
    val id: String,
    val email: String,
    val role: String = "user",
    val status: String = "active",
    @SerialName("quota_bytes") val quotaBytes: Long = 0,
    @SerialName("used_bytes") val usedBytes: Long = 0
)

@Serializable
data class FolderDto(
    val id: String,
    val name: String,
    val position: Int = 0,
    val version: Int = 1
)

@Serializable
data class SubscriptionDto(
    val id: String,
    @SerialName("source_id") val sourceId: String = "",
    @SerialName("folder_id") val folderId: String? = null,
    val title: String = "",
    val url: String = "",
    @SerialName("unread_count") val unreadCount: Int = 0,
    val paused: Boolean = false,
    @SerialName("websub_status") val websubStatus: String? = null,
    @SerialName("fetch_status") val fetchStatus: String = ""
)

@Serializable
data class SubscriptionCreate(
    val url: String,
    @SerialName("title") val title: String = ""
)

@Serializable
data class PasswordResetRequest(
    val email: String
)

@Serializable
data class PasswordResetComplete(
    val token: String,
    @SerialName("new_password") val newPassword: String
)

@Serializable
data class ArticleSummaryDto(
    val id: String,
    @SerialName("subscription_id") val subscriptionId: String? = null,
    @SerialName("folder_id") val folderId: String? = null,
    val title: String = "",
    val author: String = "",
    val url: String = "",
    @SerialName("published_at") val publishedAt: String? = null,
    @SerialName("fetched_at") val fetchedAt: String? = null,
    val summary: String = "",
    @SerialName("is_read") val isRead: Boolean = false,
    @SerialName("is_starred") val isStarred: Boolean = false,
    @SerialName("state_version") val stateVersion: Int = 1,
    @SerialName("content_version") val contentVersion: Int = 1,
    @SerialName("has_assets") val hasAssets: Boolean = false
)

@Serializable
data class ArticleDto(
    val id: String,
    @SerialName("subscription_id") val subscriptionId: String? = null,
    @SerialName("folder_id") val folderId: String? = null,
    val title: String = "",
    val author: String = "",
    val url: String = "",
    @SerialName("published_at") val publishedAt: String? = null,
    @SerialName("fetched_at") val fetchedAt: String? = null,
    val summary: String = "",
    @SerialName("is_read") val isRead: Boolean = false,
    @SerialName("is_starred") val isStarred: Boolean = false,
    @SerialName("state_version") val stateVersion: Int = 1,
    @SerialName("content_version") val contentVersion: Int = 1,
    @SerialName("has_assets") val hasAssets: Boolean = false,
    @SerialName("content_html") val contentHtml: String = "",
    @SerialName("content_text") val contentText: String = "",
    @SerialName("content_etag") val contentEtag: String = "",
    @SerialName("fulltext_status") val fulltextStatus: String = ""
)

@Serializable
data class ArticlePageDto(
    val items: List<ArticleSummaryDto> = emptyList(),
    @SerialName("next_cursor") val nextCursor: String? = null,
    @SerialName("has_more") val hasMore: Boolean = false,
    @SerialName("server_seq") val serverSeq: Long = 0
)

@Serializable
data class ArticleStateDto(
    @SerialName("article_id") val articleId: String,
    @SerialName("is_read") val isRead: Boolean,
    @SerialName("is_starred") val isStarred: Boolean,
    val version: Int = 1,
    val seq: Long = 0,
    @SerialName("updated_at") val updatedAt: String? = null
)

@Serializable
data class StatePatch(
    @SerialName("mutation_id") val mutationId: String,
    @SerialName("is_read") val isRead: Boolean? = null,
    @SerialName("is_starred") val isStarred: Boolean? = null
)

@Serializable
data class BulkChangeDto(
    val scope: String = "",
    @SerialName("folder_id") val folderId: String? = null,
    @SerialName("subscription_id") val subscriptionId: String? = null,
    @SerialName("effective_before") val effectiveBefore: String? = null,
    val updated: Int = 0
)

@Serializable
data class ChangeDto(
    val seq: Long,
    val type: String,
    val id: String,
    val op: String,
    val article: ArticleSummaryDto? = null,
    val state: ArticleStateDto? = null,
    val subscription: SubscriptionDto? = null,
    val folder: FolderDto? = null,
    val bulk: BulkChangeDto? = null
)

@Serializable
data class ChangePageDto(
    @SerialName("since_seq") val sinceSeq: Long,
    @SerialName("next_seq") val nextSeq: Long,
    @SerialName("has_more") val hasMore: Boolean = false,
    val changes: List<ChangeDto> = emptyList(),
    @SerialName("server_time") val serverTime: String? = null,
    @SerialName("oldest_retained_seq") val oldestRetainedSeq: Long = 0
)

@Serializable
data class BootstrapDto(
    @SerialName("snapshot_id") val snapshotId: String,
    val seq: Long,
    @SerialName("generated_at") val generatedAt: String? = null,
    @SerialName("oldest_retained_seq") val oldestRetainedSeq: Long = 0,
    val folders: List<FolderDto> = emptyList(),
    val subscriptions: List<SubscriptionDto> = emptyList(),
    val articles: List<ArticleSummaryDto> = emptyList(),
    @SerialName("next_cursor") val nextCursor: String? = null
)

@Serializable
data class SyncStatusDto(
    @SerialName("current_seq") val currentSeq: Long = 0,
    @SerialName("oldest_retained_seq") val oldestRetainedSeq: Long = 1,
    @SerialName("snapshot_ttl_seconds") val snapshotTtlSeconds: Int = 600
)

@Serializable
data class JobDto(
    val id: String,
    val kind: String = "",
    val status: String = "",
    val result: JsonElement? = null,
    val error: JsonElement? = null
)

@Serializable
data class ProblemDto(
    val type: String? = null,
    val title: String? = null,
    val status: Int = 0,
    val detail: String? = null,
    val code: String? = null
)

@Serializable
data class ItemsDto<T>(
    val items: List<T> = emptyList(),
    val total: Int = 0
)
