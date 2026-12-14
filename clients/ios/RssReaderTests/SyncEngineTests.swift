import XCTest
@testable import RssReader

final class SyncEngineTests: XCTestCase {

    private func local(
        id: String = "a1",
        title: String = "本地标题",
        isRead: Bool = false,
        isStarred: Bool = false,
        stateVersion: Int = 1,
        contentVersion: Int = 1
    ) -> CachedArticle {
        CachedArticle(
            id: id,
            subscriptionId: "s1",
            folderId: nil,
            title: title,
            author: "作者",
            url: "https://example.com/\(id)",
            publishedAt: Date(timeIntervalSince1970: 1_700_000_000),
            fetchedAt: Date(timeIntervalSince1970: 1_700_000_100),
            summary: "摘要",
            isRead: isRead,
            isStarred: isStarred,
            stateVersion: stateVersion,
            contentVersion: contentVersion,
            hasAssets: false
        )
    }

    private func summary(isRead: Bool, isStarred: Bool) -> ArticleSummary {
        ArticleSummary(
            id: "a1",
            subscriptionId: "s1",
            folderId: nil,
            title: "服务端标题",
            author: "作者",
            url: "https://example.com/a1",
            publishedAt: "2026-12-14T10:00:00Z",
            fetchedAt: "2026-12-14T10:05:00Z",
            summary: "服务端摘要",
            isRead: isRead,
            isStarred: isStarred,
            stateVersion: 3,
            contentVersion: 2,
            hasAssets: false
        )
    }

    func testParseDateAcceptsRFC3339AndRejectsGarbage() {
        XCTAssertNotNil(SyncEngine.parseDate("2026-12-14T10:00:00Z"))
        XCTAssertNotNil(SyncEngine.parseDate("2026-12-14T10:00:00.123Z"))
        XCTAssertNil(SyncEngine.parseDate("not-a-time"))
        XCTAssertNil(SyncEngine.parseDate(nil))
    }

    func testArticleFromKeepsLocalMetadataWhenServerOmitsFields() {
        let dto = ArticleSummary(
            id: "a1",
            subscriptionId: nil,
            folderId: nil,
            title: "",
            author: "",
            url: "",
            publishedAt: nil,
            fetchedAt: nil,
            summary: "",
            isRead: false,
            isStarred: false,
            stateVersion: 1,
            contentVersion: 1,
            hasAssets: false
        )
        let merged = SyncEngine.article(from: dto, existing: local())
        XCTAssertEqual(merged.title, "本地标题")
        XCTAssertEqual(merged.subscriptionId, "s1")
        XCTAssertEqual(merged.publishedAt, Date(timeIntervalSince1970: 1_700_000_000))
    }

    func testDeleteChangeRemovesLocalArticle() {
        let change = Change(
            seq: 9,
            type: "article",
            id: "a1",
            op: "delete",
            article: nil,
            state: nil,
            subscription: nil,
            folder: nil,
            bulk: nil
        )
        XCTAssertNil(SyncEngine.apply(articleChange: change, existing: local(), hasPending: false))
    }

    func testServerUpsertOverwritesFlagsWithoutPendingMutation() {
        let change = Change(
            seq: 10,
            type: "article",
            id: "a1",
            op: "upsert",
            article: summary(isRead: true, isStarred: true),
            state: nil,
            subscription: nil,
            folder: nil,
            bulk: nil
        )
        let merged = SyncEngine.apply(articleChange: change, existing: local(), hasPending: false)
        XCTAssertEqual(merged?.title, "服务端标题")
        XCTAssertEqual(merged?.isRead, true)
        XCTAssertEqual(merged?.isStarred, true)
        XCTAssertEqual(merged?.stateVersion, 3)
    }

    func testPendingMutationKeepsOptimisticFlags() {
        let change = Change(
            seq: 11,
            type: "article",
            id: "a1",
            op: "upsert",
            article: summary(isRead: false, isStarred: false),
            state: nil,
            subscription: nil,
            folder: nil,
            bulk: nil
        )
        let merged = SyncEngine.apply(articleChange: change, existing: local(isRead: true), hasPending: true)
        XCTAssertEqual(merged?.isRead, true)
        XCTAssertEqual(merged?.title, "服务端标题")
    }

    func testStateChangeIgnoredWhilePending() {
        let state = ArticleState(articleId: "a1", isRead: true, isStarred: false, version: 7, seq: 12)
        XCTAssertNil(SyncEngine.apply(stateChange: state, existing: local(), hasPending: true))

        let applied = SyncEngine.apply(stateChange: state, existing: local(), hasPending: false)
        XCTAssertEqual(applied?.isRead, true)
        XCTAssertEqual(applied?.stateVersion, 7)
    }

    func testBodyRefreshFollowsContentVersion() {
        let article = local(contentVersion: 2)
        let stale = CachedBody(
            articleId: "a1",
            html: "<p>x</p>",
            text: "x",
            contentEtag: "etag",
            fulltextStatus: "feed",
            contentVersion: 1,
            cachedAt: Date()
        )
        XCTAssertTrue(SyncEngine.bodyNeedsRefresh(article: article, body: stale))
        XCTAssertFalse(bodyNeedsRefresh(article: article, body: stale, contentVersion: 2))
        XCTAssertTrue(SyncEngine.bodyNeedsRefresh(article: article, body: nil))
    }
}

private extension SyncEngineTests {
    func bodyNeedsRefresh(article: CachedArticle, body: CachedBody?, contentVersion: Int) -> Bool {
        var updated = body
        updated?.contentVersion = contentVersion
        return SyncEngine.bodyNeedsRefresh(article: article, body: updated)
    }
}
