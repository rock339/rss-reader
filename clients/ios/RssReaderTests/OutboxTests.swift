import XCTest
@testable import RssReader

final class OutboxTests: XCTestCase {

    private func op(
        id: String,
        articleId: String = "a1",
        isRead: Bool? = nil,
        isStarred: Bool? = nil,
        createdAt: Date = Date(timeIntervalSince1970: 1_000),
        attempts: Int = 0,
        nextAttemptAt: Date = .distantPast
    ) -> PendingMutation {
        PendingMutation(
            id: id,
            articleId: articleId,
            isRead: isRead,
            isStarred: isStarred,
            createdAt: createdAt,
            attempts: attempts,
            nextAttemptAt: nextAttemptAt,
            lastError: ""
        )
    }

    func testEnqueueCoalescesUnsentPatches() {
        var queue = Outbox.enqueue(
            queue: [],
            articleID: "a1",
            isRead: true,
            isStarred: nil,
            now: Date(timeIntervalSince1970: 100),
            id: "m1"
        )
        queue = Outbox.enqueue(
            queue: queue,
            articleID: "a1",
            isRead: nil,
            isStarred: true,
            now: Date(timeIntervalSince1970: 200),
            id: "m2"
        )
        XCTAssertEqual(queue.count, 1)
        XCTAssertEqual(queue[0].isRead, true)
        XCTAssertEqual(queue[0].isStarred, true)
        XCTAssertEqual(queue[0].createdAt, Date(timeIntervalSince1970: 100))
    }

    func testEnqueueKeepsRetriedOperationOrderedBeforeNewIntent() {
        let retried = op(id: "m1", isRead: true, attempts: 1, nextAttemptAt: Date(timeIntervalSince1970: 5_000))
        let queue = Outbox.enqueue(
            queue: [retried],
            articleID: "a1",
            isRead: nil,
            isStarred: true,
            now: Date(timeIntervalSince1970: 2_000),
            id: "m2"
        )
        XCTAssertEqual(queue.map(\.id), ["m1", "m2"])
    }

    func testDueSkipsBackoff() {
        let queue = [
            op(id: "m1", nextAttemptAt: Date(timeIntervalSince1970: 10_000)),
            op(id: "m2", createdAt: Date(timeIntervalSince1970: 2_000))
        ]
        XCTAssertEqual(Outbox.due(queue: queue, now: Date(timeIntervalSince1970: 5_000))?.id, "m2")
        XCTAssertEqual(Outbox.due(queue: queue, now: Date(timeIntervalSince1970: 12_000))?.id, "m1")
    }

    func testFlushAcksEveryDueOperationInOrder() async {
        let queue = [
            op(id: "m1", createdAt: Date(timeIntervalSince1970: 1)),
            op(id: "m2", createdAt: Date(timeIntervalSince1970: 2))
        ]
        var sent: [String] = []
        let result = await Outbox.flush(queue: queue, now: { Date(timeIntervalSince1970: 10_000) }) { mutation in
            sent.append(mutation.id)
        }
        XCTAssertEqual(sent, ["m1", "m2"])
        XCTAssertTrue(result.queue.isEmpty)
        XCTAssertEqual(result.acked.count, 2)
        XCTAssertTrue(result.dropped.isEmpty)
        XCTAssertFalse(result.stoppedOnAuth)
    }

    func testFlushStopsOn401WithoutDropping() async {
        let queue = [op(id: "m1"), op(id: "m2", createdAt: Date(timeIntervalSince1970: 2_000))]
        let result = await Outbox.flush(queue: queue, now: { Date(timeIntervalSince1970: 1) }) { _ in
            throw APIError(status: 401, code: "unauthorized", detail: "登录失效")
        }
        XCTAssertTrue(result.stoppedOnAuth)
        XCTAssertEqual(result.queue.count, 2)
        XCTAssertTrue(result.dropped.isEmpty)
    }

    func testFlushDropsTerminalErrorsAndContinues() async {
        let queue = [op(id: "m1"), op(id: "m2", createdAt: Date(timeIntervalSince1970: 2_000))]
        var calls = 0
        let result = await Outbox.flush(queue: queue, now: { Date(timeIntervalSince1970: 1) }) { _ in
            calls += 1
            if calls == 1 {
                throw APIError(status: 404, code: "not_found", detail: "文章不存在")
            }
        }
        XCTAssertEqual(result.dropped.map(\.id), ["m1"])
        XCTAssertEqual(result.queue.map(\.id), ["m2"])
        XCTAssertEqual(result.acked.map(\.id), ["m2"])
    }

    func testFlushBacksOffTransientErrors() async {
        let now = Date(timeIntervalSince1970: 1_000)
        let queue = [op(id: "m1"), op(id: "m2", createdAt: Date(timeIntervalSince1970: 2_000))]
        let result = await Outbox.flush(queue: queue, now: { now }) { _ in
            throw APIError(status: 503, code: "feed_http_error", detail: "上游不可用")
        }
        let retried = result.queue.first { $0.id == "m1" }
        XCTAssertEqual(retried?.attempts, 1)
        XCTAssertEqual(retried?.nextAttemptAt, now.addingTimeInterval(1))
        XCTAssertEqual(result.queue.first { $0.id == "m2" }?.attempts, 0)
        XCTAssertTrue(result.acked.isEmpty)
    }

    func testRetryDelayDoublesAndCaps() {
        XCTAssertEqual(Outbox.retryDelay(attempts: 1), 1)
        XCTAssertEqual(Outbox.retryDelay(attempts: 2), 2)
        XCTAssertEqual(Outbox.retryDelay(attempts: 3), 4)
        XCTAssertEqual(Outbox.retryDelay(attempts: 40), 300)
    }

    func testTerminalClassification() {
        XCTAssertTrue(Outbox.isTerminal(status: 409, code: "idempotency_key_reused"))
        XCTAssertFalse(Outbox.isTerminal(status: 409, code: "version_conflict"))
        XCTAssertTrue(Outbox.isTerminal(status: 422, code: "validation_failed"))
        XCTAssertFalse(Outbox.isTerminal(status: 500, code: "internal_error"))
        XCTAssertTrue(Outbox.shouldStopOnAuth(status: 401, code: "unauthorized"))
    }
}
