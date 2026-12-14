import Foundation

/// One offline mutation. `id` doubles as the Idempotency-Key so a retry after a
/// lost response cannot apply twice.
struct PendingMutation: Codable, Identifiable, Equatable {
    var id: String
    var articleId: String
    var isRead: Bool?
    var isStarred: Bool?
    var createdAt: Date
    var attempts: Int
    var nextAttemptAt: Date
    var lastError: String
}

/// Pure outbox logic mirroring web/src/outbox.js and the Android client:
/// ordered replay, coalescing of unsent intents per article, exponential
/// backoff, terminal-error drops and an auth stop.
enum Outbox {

    static func enqueue(
        queue: [PendingMutation],
        articleId: String,
        isRead: Bool?,
        isStarred: Bool?,
        now: Date,
        id: String
    ) -> [PendingMutation] {
        var kept: [PendingMutation] = []
        var mergedRead: Bool?
        var mergedStarred: Bool?
        var mergeTarget: PendingMutation?
        for op in queue {
            if op.articleId == articleId && op.attempts == 0 {
                mergedRead = op.isRead ?? mergedRead
                mergedStarred = op.isStarred ?? mergedStarred
                mergeTarget = op
                continue
            }
            kept.append(op)
        }
        let merged = PendingMutation(
            id: id,
            articleId: articleId,
            isRead: isRead ?? mergedRead,
            isStarred: isStarred ?? mergedStarred,
            createdAt: mergeTarget?.createdAt ?? now,
            attempts: 0,
            nextAttemptAt: .distantPast,
            lastError: ""
        )
        kept.append(merged)
        return kept.sorted { lhs, rhs in
            if lhs.createdAt != rhs.createdAt { return lhs.createdAt < rhs.createdAt }
            return lhs.id < rhs.id
        }
    }

    static func due(queue: [PendingMutation], now: Date) -> PendingMutation? {
        queue
            .sorted { $0.createdAt == $1.createdAt ? $0.id < $1.id : $0.createdAt < $1.createdAt }
            .first { $0.nextAttemptAt <= now }
    }

    static func ack(queue: [PendingMutation], id: String) -> [PendingMutation] {
        queue.filter { $0.id != id }
    }

    static func retry(queue: [PendingMutation], id: String, now: Date, error: String) -> [PendingMutation] {
        queue.map { op in
            guard op.id == id else { return op }
            let attempts = op.attempts + 1
            var updated = op
            updated.attempts = attempts
            updated.nextAttemptAt = now.addingTimeInterval(retryDelay(attempts: attempts))
            updated.lastError = error
            return updated
        }
    }

    static func retryDelay(attempts: Int, base: TimeInterval = 1, cap: TimeInterval = 300) -> TimeInterval {
        guard attempts > 0 else { return 0 }
        let shift = min(attempts - 1, 20)
        return min(base * pow(2, Double(shift)), cap)
    }

    static func isTerminal(status: Int, code: String) -> Bool {
        status == 400 || status == 404 || status == 410 || status == 422 ||
            (status == 409 && code == "idempotency_key_reused")
    }

    static func shouldStopOnAuth(status: Int, code: String) -> Bool {
        status == 401 || code == "unauthorized"
    }

    struct FlushResult {
        var queue: [PendingMutation]
        var acked: [PendingMutation]
        var dropped: [PendingMutation]
        var stoppedOnAuth: Bool
    }

    /// Replays due operations in order. Auth failures stop without discarding;
    /// transient failures back off and stop so order is preserved.
    static func flush(
        queue: [PendingMutation],
        now: @escaping () -> Date = Date.init,
        maxOps: Int = 100,
        send: (PendingMutation) async throws -> Void
    ) async -> FlushResult {
        var current = queue.sorted { $0.createdAt == $1.createdAt ? $0.id < $1.id : $0.createdAt < $1.createdAt }
        var acked: [PendingMutation] = []
        var dropped: [PendingMutation] = []
        var stoppedOnAuth = false
        var sent = 0
        while sent < maxOps {
            guard let op = due(queue: current, now: now()) else { break }
            do {
                try await send(op)
                current = ack(queue: current, id: op.id)
                acked.append(op)
                sent += 1
            } catch let error as APIError {
                if shouldStopOnAuth(status: error.status, code: error.code) {
                    stoppedOnAuth = true
                    break
                }
                if isTerminal(status: error.status, code: error.code) {
                    current = ack(queue: current, id: op.id)
                    dropped.append(op)
                    sent += 1
                    continue
                }
                current = retry(queue: current, id: op.id, now: now(), error: error.detail)
                break
            } catch {
                current = retry(queue: current, id: op.id, now: now(), error: error.localizedDescription)
                break
            }
        }
        return FlushResult(queue: current, acked: acked, dropped: dropped, stoppedOnAuth: stoppedOnAuth)
    }
}
