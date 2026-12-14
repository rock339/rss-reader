package com.rssreader.mobile

import com.rssreader.mobile.data.ApiException
import com.rssreader.mobile.data.Outbox
import com.rssreader.mobile.data.PendingMutation
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

class OutboxTest {

    private fun op(
        id: String,
        articleId: String = "a1",
        isRead: Boolean? = null,
        isStarred: Boolean? = null,
        createdAt: Long = 1_000,
        attempts: Int = 0,
        nextAttemptAt: Long = 0
    ) = PendingMutation(id, articleId, isRead, isStarred, createdAt, attempts, nextAttemptAt, "")

    @Test
    fun `enqueue coalesces unsent patches for the same article`() {
        var queue = Outbox.enqueue(emptyList(), "a1", true, null, now = 100, id = "m1")
        queue = Outbox.enqueue(queue, "a1", null, true, now = 200, id = "m2")

        assertEquals(1, queue.size)
        assertEquals(true, queue[0].isRead)
        assertEquals(true, queue[0].isStarred)
        assertEquals(100, queue[0].createdAt)
    }

    @Test
    fun `enqueue keeps retried operations so intents stay ordered`() {
        val retried = op("m1", isRead = true, attempts = 1, nextAttemptAt = 5_000)
        val queue = Outbox.enqueue(listOf(retried), "a1", isStarred = true, now = 2_000, id = "m2")

        assertEquals(2, queue.size)
        assertEquals("m1", queue[0].id)
        assertEquals("m2", queue[1].id)
    }

    @Test
    fun `due skips operations waiting for backoff`() {
        val queue = listOf(
            op("m1", nextAttemptAt = 10_000),
            op("m2", nextAttemptAt = 0, createdAt = 2_000)
        )
        assertEquals("m2", Outbox.due(queue, now = 5_000)?.id)
        assertEquals("m1", Outbox.due(queue, now = 12_000)?.id)
    }

    @Test
    fun `flush acks every due operation in order`() = runTest {
        val queue = listOf(op("m1", createdAt = 1), op("m2", createdAt = 2))
        val sent = mutableListOf<String>()
        val result = Outbox.flush(queue, now = { 10_000 }) { sent.add(it.id) }

        assertEquals(listOf("m1", "m2"), sent)
        assertTrue(result.queue.isEmpty())
        assertEquals(2, result.acked.size)
        assertTrue(result.dropped.isEmpty())
        assertFalse(result.stoppedOnAuth)
    }

    @Test
    fun `flush stops on 401 without dropping the queue`() = runTest {
        val queue = listOf(op("m1"), op("m2", createdAt = 2_000))
        val result = Outbox.flush(queue, now = { 1 }) { throw ApiException(401, "unauthorized", "登录失效") }

        assertTrue(result.stoppedOnAuth)
        assertEquals(2, result.queue.size)
        assertTrue(result.dropped.isEmpty())
    }

    @Test
    fun `flush drops terminal errors and continues`() = runTest {
        var calls = 0
        val queue = listOf(op("m1"), op("m2", createdAt = 2_000))
        val result = Outbox.flush(queue, now = { 1 }) {
            calls += 1
            if (calls == 1) throw ApiException(404, "not_found", "文章不存在")
        }

        assertEquals(1, result.dropped.size)
        assertEquals("m1", result.dropped.single().id)
        assertTrue(result.queue.isEmpty())
        assertEquals("m2", result.acked.single().id)
    }

    @Test
    fun `flush backs off network errors with exponential delay`() = runTest {
        val queue = listOf(op("m1"), op("m2", createdAt = 2_000))
        val now = 1_000L
        val result = Outbox.flush(queue, now = { now }) {
            throw ApiException(503, "feed_http_error", "上游不可用")
        }

        val retried = result.queue.first { it.id == "m1" }
        assertEquals(1, retried.attempts)
        assertEquals(now + 1_000, retried.nextAttemptAt)
        assertEquals(0, result.queue.first { it.id == "m2" }.attempts)
        assertTrue(result.acked.isEmpty())
    }

    @Test
    fun `retry delay doubles and caps at five minutes`() {
        assertEquals(1_000, Outbox.retryDelayMillis(1))
        assertEquals(2_000, Outbox.retryDelayMillis(2))
        assertEquals(4_000, Outbox.retryDelayMillis(3))
        assertEquals(300_000, Outbox.retryDelayMillis(40))
    }

    @Test
    fun `idempotency reuse is terminal but other conflicts retry`() {
        assertTrue(Outbox.isTerminal(409, "idempotency_key_reused"))
        assertFalse(Outbox.isTerminal(409, "version_conflict"))
        assertTrue(Outbox.isTerminal(422, "validation_failed"))
        assertFalse(Outbox.isTerminal(500, "internal_error"))
    }
}
