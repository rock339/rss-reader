package com.rssreader.mobile

import com.rssreader.mobile.data.ArticleStateDto
import com.rssreader.mobile.data.ArticleSummaryDto
import com.rssreader.mobile.data.ChangeDto
import com.rssreader.mobile.data.SyncEngine
import com.rssreader.mobile.data.db.ArticleEntity
import com.rssreader.mobile.data.db.BodyEntity
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

class SyncEngineTest {

    private fun local(
        id: String = "a1",
        title: String = "本地标题",
        isRead: Boolean = false,
        isStarred: Boolean = false,
        stateVersion: Int = 1,
        contentVersion: Int = 1
    ) = ArticleEntity(
        id = id,
        subscriptionId = "s1",
        folderId = null,
        title = title,
        author = "作者",
        url = "https://example.com/a1",
        publishedAt = 1_700_000_000_000,
        fetchedAt = 1_700_000_100_000,
        summary = "摘要",
        isRead = isRead,
        isStarred = isStarred,
        stateVersion = stateVersion,
        contentVersion = contentVersion,
        hasAssets = false
    )

    private fun summary(isRead: Boolean, isStarred: Boolean) = ArticleSummaryDto(
        id = "a1",
        subscriptionId = "s1",
        title = "服务端标题",
        author = "作者",
        url = "https://example.com/a1",
        publishedAt = "2026-12-14T10:00:00Z",
        fetchedAt = "2026-12-14T10:05:00Z",
        summary = "服务端摘要",
        isRead = isRead,
        isStarred = isStarred,
        stateVersion = 3,
        contentVersion = 2
    )

    @Test
    fun `parseTimestamp accepts RFC3339 and rejects garbage`() {
        assertEquals(1_797_242_400_000, SyncEngine.parseTimestamp("2026-12-14T10:00:00Z"))
        assertEquals(0, SyncEngine.parseTimestamp("not-a-time"))
        assertEquals(0, SyncEngine.parseTimestamp(null))
    }

    @Test
    fun `articleFrom keeps local metadata when the server omits fields`() {
        val merged = SyncEngine.articleFrom(
            ArticleSummaryDto(id = "a1", publishedAt = null, fetchedAt = null),
            local()
        )
        assertEquals("本地标题", merged.title)
        assertEquals(1_700_000_000_000, merged.publishedAt)
        assertEquals("s1", merged.subscriptionId)
    }

    @Test
    fun `article change with op delete removes the local row`() {
        val change = ChangeDto(seq = 9, type = "article", id = "a1", op = "delete")
        assertNull(SyncEngine.applyArticleChange(change, local(), hasPending = false))
    }

    @Test
    fun `server upsert overwrites local flags when no mutation is pending`() {
        val change = ChangeDto(
            seq = 10,
            type = "article",
            id = "a1",
            op = "upsert",
            article = summary(isRead = true, isStarred = true)
        )
        val merged = SyncEngine.applyArticleChange(change, local(), hasPending = false)
        assertEquals("服务端标题", merged?.title)
        assertTrue(merged!!.isRead)
        assertTrue(merged.isStarred)
        assertEquals(3, merged.stateVersion)
    }

    @Test
    fun `pending mutation keeps optimistic flags during an upsert`() {
        val change = ChangeDto(
            seq = 11,
            type = "article",
            id = "a1",
            op = "upsert",
            article = summary(isRead = false, isStarred = false)
        )
        val merged = SyncEngine.applyArticleChange(change, local(isRead = true), hasPending = true)
        assertTrue("optimistic read flag must survive", merged!!.isRead)
        assertEquals("服务端标题", merged.title)
    }

    @Test
    fun `state change is ignored while a mutation is pending`() {
        val state = ArticleStateDto(articleId = "a1", isRead = true, isStarred = false, version = 7)
        assertNull(SyncEngine.applyStateChange(state, local(isRead = false), hasPending = true))

        val applied = SyncEngine.applyStateChange(state, local(isRead = false), hasPending = false)
        assertTrue(applied!!.isRead)
        assertEquals(7, applied.stateVersion)
    }

    @Test
    fun `state change for an unknown article is skipped`() {
        val state = ArticleStateDto(articleId = "missing", isRead = true, isStarred = false, version = 2)
        assertNull(SyncEngine.applyStateChange(state, null, hasPending = false))
    }

    @Test
    fun `body refresh follows content version, not the article row`() {
        val article = local(contentVersion = 2)
        val stale = BodyEntity("a1", "<p>x</p>", "x", "etag", "feed", contentVersion = 1, cachedAt = 0)
        val fresh = stale.copy(contentVersion = 2)

        assertTrue(SyncEngine.bodyNeedsRefresh(article, stale))
        assertFalse(SyncEngine.bodyNeedsRefresh(article, fresh))
        assertTrue(SyncEngine.bodyNeedsRefresh(article, null))
        assertTrue(SyncEngine.bodyNeedsRefresh(article, fresh.copy(html = "")))
    }
}
