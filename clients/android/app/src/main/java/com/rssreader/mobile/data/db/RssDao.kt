package com.rssreader.mobile.data.db

import androidx.room.Dao
import androidx.room.Query
import androidx.room.Upsert

@Dao
interface RssDao {

    @Query(
        """
        SELECT * FROM articles
        WHERE (:subscriptionId IS NULL OR subscriptionId = :subscriptionId)
          AND (:folderId IS NULL OR folderId = :folderId)
          AND (:state = 'all'
               OR (:state = 'unread' AND isRead = 0)
               OR (:state = 'starred' AND isStarred = 1))
          AND (:q = '' OR title LIKE '%' || :q || '%' OR summary LIKE '%' || :q || '%')
        ORDER BY publishedAt DESC
        LIMIT :limit
        """
    )
    suspend fun queryArticles(
        subscriptionId: String?,
        folderId: String?,
        state: String,
        q: String,
        limit: Int = 500
    ): List<ArticleEntity>

    @Query("SELECT * FROM articles WHERE id = :id")
    suspend fun article(id: String): ArticleEntity?

    @Query("SELECT * FROM articles WHERE id IN (:ids)")
    suspend fun articlesByIds(ids: List<String>): List<ArticleEntity>

    @Upsert
    suspend fun upsertArticles(items: List<ArticleEntity>)

    @Upsert
    suspend fun upsertArticle(item: ArticleEntity)

    @Query("DELETE FROM articles WHERE id = :id")
    suspend fun deleteArticle(id: String)

    @Query(
        """
        UPDATE articles
        SET isRead = :isRead, isStarred = :isStarred, stateVersion = :version
        WHERE id = :id
        """
    )
    suspend fun updateState(id: String, isRead: Boolean, isStarred: Boolean, version: Int)

    @Query("UPDATE articles SET isRead = 1 WHERE folderId = :folderId")
    suspend fun markFolderRead(folderId: String)

    @Query("UPDATE articles SET isRead = 1 WHERE subscriptionId = :subscriptionId")
    suspend fun markSubscriptionRead(subscriptionId: String)

    @Query("SELECT COUNT(*) FROM articles WHERE isRead = 0")
    suspend fun unreadCount(): Int

    @Query("SELECT COUNT(*) FROM articles WHERE id = :id")
    suspend fun articleCount(id: String): Int

    // --- bodies -------------------------------------------------------------

    @Query("SELECT * FROM bodies WHERE articleId = :articleId")
    suspend fun body(articleId: String): BodyEntity?

    @Upsert
    suspend fun upsertBody(body: BodyEntity)

    @Query("SELECT articleId FROM bodies")
    suspend fun bodyArticleIds(): List<String>

    @Query("DELETE FROM bodies WHERE articleId NOT IN (SELECT id FROM articles)")
    suspend fun pruneBodies()

    // --- subscriptions / folders -------------------------------------------

    @Query("SELECT * FROM subscriptions ORDER BY title")
    suspend fun subscriptions(): List<SubscriptionEntity>

    @Query("SELECT * FROM subscriptions WHERE id = :id")
    suspend fun subscription(id: String): SubscriptionEntity?

    @Upsert
    suspend fun upsertSubscriptions(items: List<SubscriptionEntity>)

    @Upsert
    suspend fun upsertSubscription(item: SubscriptionEntity)

    @Query("DELETE FROM subscriptions WHERE id = :id")
    suspend fun deleteSubscription(id: String)

    @Query("SELECT * FROM folders ORDER BY position, name")
    suspend fun folders(): List<FolderEntity>

    @Upsert
    suspend fun upsertFolders(items: List<FolderEntity>)

    @Upsert
    suspend fun upsertFolder(item: FolderEntity)

    @Query("DELETE FROM folders WHERE id = :id")
    suspend fun deleteFolder(id: String)

    // --- offline outbox -----------------------------------------------------

    @Query("SELECT * FROM pending_ops ORDER BY createdAt, id")
    suspend fun pendingOps(): List<PendingOpEntity>

    @Query("SELECT articleId FROM pending_ops")
    suspend fun pendingArticleIds(): List<String>

    @Query("SELECT COUNT(*) FROM pending_ops")
    suspend fun pendingCount(): Int

    @Upsert
    suspend fun upsertPending(op: PendingOpEntity)

    @Query("DELETE FROM pending_ops WHERE id = :id")
    suspend fun deletePending(id: String)

    @Query("DELETE FROM pending_ops")
    suspend fun clearPending()

    // --- sync metadata ------------------------------------------------------

    @Query("SELECT value FROM sync_meta WHERE key = :key")
    suspend fun meta(key: String): String?

    @Upsert
    suspend fun putMeta(meta: MetaEntity)

    // --- bootstrap staging --------------------------------------------------

    @Upsert
    suspend fun stageArticles(items: List<StagingArticleEntity>)

    @Query("SELECT * FROM staging_articles")
    suspend fun stagedArticles(): List<StagingArticleEntity>

    @Query("DELETE FROM staging_articles")
    suspend fun clearStaging()

    @Query("DELETE FROM articles")
    suspend fun clearArticles()

    @Query("DELETE FROM subscriptions")
    suspend fun clearSubscriptions()

    @Query("DELETE FROM folders")
    suspend fun clearFolders()
}
