import Foundation

/// Pure mapping/merge rules for the sync protocol, kept free of UI and storage
/// so they are unit testable with XCTest.
///
/// Conflict policy: a local pending mutation wins over incoming server state
/// until the outbox acknowledges it; otherwise the server (last arrival) wins.
enum SyncEngine {

    private static let isoFormatter: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime, .withFractionalSeconds]
        return formatter
    }()

    private static let isoFormatterNoFraction: ISO8601DateFormatter = {
        let formatter = ISO8601DateFormatter()
        formatter.formatOptions = [.withInternetDateTime]
        return formatter
    }()

    static func parseDate(_ iso: String?) -> Date? {
        guard let iso, !iso.isEmpty else { return nil }
        return isoFormatter.date(from: iso) ?? isoFormatterNoFraction.date(from: iso)
    }

    static func article(from dto: ArticleSummary, existing: CachedArticle?) -> CachedArticle {
        CachedArticle(
            id: dto.id,
            subscriptionId: dto.subscriptionId ?? existing?.subscriptionId,
            folderId: dto.folderId ?? existing?.folderId,
            title: dto.title.isEmpty ? (existing?.title ?? "") : dto.title,
            author: dto.author.isEmpty ? (existing?.author ?? "") : dto.author,
            url: dto.url.isEmpty ? (existing?.url ?? "") : dto.url,
            publishedAt: parseDate(dto.publishedAt) ?? existing?.publishedAt ?? parseDate(dto.fetchedAt),
            fetchedAt: parseDate(dto.fetchedAt) ?? existing?.fetchedAt,
            summary: dto.summary,
            isRead: dto.isRead,
            isStarred: dto.isStarred,
            stateVersion: dto.stateVersion,
            contentVersion: dto.contentVersion,
            hasAssets: dto.hasAssets
        )
    }

    static func article(from dto: ArticleDetail, existing: CachedArticle?) -> CachedArticle {
        CachedArticle(
            id: dto.id,
            subscriptionId: dto.subscriptionId ?? existing?.subscriptionId,
            folderId: dto.folderId ?? existing?.folderId,
            title: dto.title.isEmpty ? (existing?.title ?? "") : dto.title,
            author: dto.author.isEmpty ? (existing?.author ?? "") : dto.author,
            url: dto.url.isEmpty ? (existing?.url ?? "") : dto.url,
            publishedAt: parseDate(dto.publishedAt) ?? existing?.publishedAt ?? parseDate(dto.fetchedAt),
            fetchedAt: parseDate(dto.fetchedAt) ?? existing?.fetchedAt,
            summary: dto.summary,
            isRead: dto.isRead,
            isStarred: dto.isStarred,
            stateVersion: dto.stateVersion,
            contentVersion: dto.contentVersion,
            hasAssets: dto.hasAssets
        )
    }

    /// Returns nil when the server change is a delete tombstone.
    static func apply(articleChange: Change, existing: CachedArticle?, hasPending: Bool) -> CachedArticle? {
        if change.op == "delete" { return nil }
        guard let dto = change.article else { return existing }
        let merged = article(from: dto, existing: existing)
        guard hasPending, let existing else { return merged }
        var kept = merged
        kept.isRead = existing.isRead
        kept.isStarred = existing.isStarred
        kept.stateVersion = existing.stateVersion
        return kept
    }

    static func apply(stateChange: ArticleState, existing: CachedArticle?, hasPending: Bool) -> CachedArticle? {
        guard let existing, !hasPending else { return nil }
        var updated = existing
        updated.isRead = stateChange.isRead
        updated.isStarred = stateChange.isStarred
        updated.stateVersion = stateChange.version
        return updated
    }

    static func body(from dto: ArticleDetail, now: Date) -> CachedBody {
        CachedBody(
            articleId: dto.id,
            html: dto.contentHtml,
            text: dto.contentText,
            contentEtag: dto.contentEtag,
            fulltextStatus: dto.fulltextStatus,
            contentVersion: dto.contentVersion,
            cachedAt: now
        )
    }

    /// A cached body stays valid while its content version matches the article.
    static func bodyNeedsRefresh(article: CachedArticle, body: CachedBody?) -> Bool {
        guard let body else { return true }
        if body.html.isEmpty { return true }
        return body.contentVersion != article.contentVersion
    }
}
