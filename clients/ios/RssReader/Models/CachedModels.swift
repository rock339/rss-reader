import Foundation

/// Article metadata cached for offline reading.
struct CachedArticle: Codable, Identifiable, Equatable {
    let id: String
    var subscriptionId: String?
    var folderId: String?
    var title: String
    var author: String
    var url: String
    var publishedAt: Date?
    var fetchedAt: Date?
    var summary: String
    var isRead: Bool
    var isStarred: Bool
    var stateVersion: Int
    var contentVersion: Int
    var hasAssets: Bool
}

/// Cached article body plus the ETag/content version used for revalidation.
struct CachedBody: Codable, Equatable {
    var articleId: String
    var html: String
    var text: String
    var contentEtag: String
    var fulltextStatus: String
    var contentVersion: Int
    var cachedAt: Date
}
