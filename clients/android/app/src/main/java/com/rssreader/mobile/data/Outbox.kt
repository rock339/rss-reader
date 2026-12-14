package com.rssreader.mobile.data

/**
 * Pure offline-outbox logic, deliberately free of Android and Room types so it
 * can be unit tested on the JVM (see OutboxTest).
 *
 * Semantics mirror web/src/outbox.js: operations are ordered, coalesced per
 * article while still unsent, retried with exponential backoff, and terminal
 * server errors (400/404/410/422, idempotency reuse) drop the operation.
 */
data class PendingMutation(
    val id: String,
    val articleId: String,
    val isRead: Boolean?,
    val isStarred: Boolean?,
    val createdAt: Long,
    val attempts: Int = 0,
    val nextAttemptAt: Long = 0,
    val lastError: String = ""
)

object Outbox {

    /** Enqueues a mutation, merging into the newest unsent op of the same article. */
    fun enqueue(
        queue: List<PendingMutation>,
        articleId: String,
        isRead: Boolean? = null,
        isStarred: Boolean? = null,
        now: Long,
        id: String
    ): List<PendingMutation> {
        val kept = mutableListOf<PendingMutation>()
        var mergedRead: Boolean? = null
        var mergedStarred: Boolean? = null
        var mergeTarget: PendingMutation? = null
        for (op in queue) {
            if (op.articleId == articleId && op.attempts == 0) {
                // Only unsent operations are merged; their intent is a subset of
                // the new patch.
                mergedRead = op.isRead ?: mergedRead
                mergedStarred = op.isStarred ?: mergedStarred
                mergeTarget = op
                continue
            }
            kept.add(op)
        }
        val op = PendingMutation(
            id = id,
            articleId = articleId,
            isRead = isRead ?: mergedRead,
            isStarred = isStarred ?: mergedStarred,
            createdAt = mergeTarget?.createdAt ?: now,
            attempts = 0,
            nextAttemptAt = 0,
            lastError = ""
        )
        kept.add(op)
        return kept.sortedWith(compareBy({ it.createdAt }, { it.id }))
    }

    fun due(queue: List<PendingMutation>, now: Long): PendingMutation? =
        queue.sortedWith(compareBy({ it.createdAt }, { it.id }))
            .firstOrNull { it.nextAttemptAt <= now }

    fun ack(queue: List<PendingMutation>, id: String): List<PendingMutation> =
        queue.filterNot { it.id == id }

    fun retry(queue: List<PendingMutation>, id: String, now: Long, error: String): List<PendingMutation> =
        queue.map { op ->
            if (op.id != id) op else {
                val attempts = op.attempts + 1
                op.copy(
                    attempts = attempts,
                    nextAttemptAt = now + retryDelayMillis(attempts),
                    lastError = error
                )
            }
        }

    fun retryDelayMillis(attempts: Int, base: Long = 1_000, cap: Long = 300_000): Long {
        if (attempts <= 0) return 0
        val shift = (attempts - 1).coerceAtMost(20)
        return (base shl shift).coerceAtMost(cap)
    }

    /** Errors that will never succeed on retry. */
    fun isTerminal(status: Int, code: String): Boolean =
        status == 400 || status == 404 || status == 410 || status == 422 ||
            (status == 409 && code == "idempotency_key_reused")

    fun shouldStopOnAuth(status: Int, code: String): Boolean = status == 401 || code == "unauthorized"

    data class FlushResult(
        val queue: List<PendingMutation>,
        val acked: List<PendingMutation>,
        val dropped: List<PendingMutation>,
        val stoppedOnAuth: Boolean
    )

    /**
     * Replays due operations in order. An auth failure stops the replay without
     * discarding anything; a network/5xx failure backs off and also stops so a
     * later intent can never overtake an earlier one.
     */
    suspend fun flush(
        queue: List<PendingMutation>,
        now: () -> Long = { System.currentTimeMillis() },
        maxOps: Int = 100,
        send: suspend (PendingMutation) -> Unit
    ): FlushResult {
        var current = queue.sortedWith(compareBy({ it.createdAt }, { it.id }))
        val acked = mutableListOf<PendingMutation>()
        val dropped = mutableListOf<PendingMutation>()
        var stoppedOnAuth = false
        var sent = 0
        while (sent < maxOps) {
            val op = due(current, now()) ?: break
            try {
                send(op)
                current = ack(current, op.id)
                acked.add(op)
                sent++
            } catch (e: ApiException) {
                if (shouldStopOnAuth(e.status, e.code)) {
                    stoppedOnAuth = true
                    break
                }
                if (isTerminal(e.status, e.code)) {
                    current = ack(current, op.id)
                    dropped.add(op)
                    sent++
                    continue
                }
                current = retry(current, op.id, now(), e.message ?: "HTTP ${e.status}")
                break
            } catch (e: Exception) {
                current = retry(current, op.id, now(), e.message ?: e.javaClass.simpleName)
                break
            }
        }
        return FlushResult(current, acked, dropped, stoppedOnAuth)
    }
}
