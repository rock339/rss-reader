import CryptoKit
import Foundation

/// Offline cache: one JSON snapshot for article metadata/subscriptions plus one
/// file per cached body and image. Writes are atomic so a crash cannot leave a
/// half-written cache behind.
actor OfflineStore {
    struct Snapshot: Codable {
        var sinceSeq: Int64 = 0
        var snapshotId: String?
        var articles: [CachedArticle] = []
        var subscriptions: [Subscription] = []
        var folders: [Folder] = []

        static let empty = Snapshot()
    }

    private let root: URL
    private let bodiesDirectory: URL
    private let imagesDirectory: URL
    private var cachedSnapshot: Snapshot

    init(root: URL? = nil) {
        let base = root ?? FileManager.default
            .urls(for: .applicationSupportDirectory, in: .userDomainMask)[0]
            .appendingPathComponent("RssReader", isDirectory: true)
        self.root = base
        self.bodiesDirectory = base.appendingPathComponent("bodies", isDirectory: true)
        self.imagesDirectory = base.appendingPathComponent("images", isDirectory: true)
        try? FileManager.default.createDirectory(at: bodiesDirectory, withIntermediateDirectories: true)
        try? FileManager.default.createDirectory(at: imagesDirectory, withIntermediateDirectories: true)
        if let data = try? Data(contentsOf: base.appendingPathComponent("snapshot.json")),
           let snapshot = try? JSONDecoder().decode(Snapshot.self, from: data) {
            self.cachedSnapshot = snapshot
        } else {
            self.cachedSnapshot = .empty
        }
    }

    func snapshot() -> Snapshot { cachedSnapshot }

    func saveSnapshot(_ snapshot: Snapshot) {
        cachedSnapshot = snapshot
        persist()
    }

    func articles(filter: String, subscriptionId: String?, query: String) -> [CachedArticle] {
        var items = cachedSnapshot.articles
        if let subscriptionId {
            items = items.filter { $0.subscriptionId == subscriptionId }
        }
        switch filter {
        case "unread": items = items.filter { !$0.isRead }
        case "starred": items = items.filter { $0.isStarred }
        default: break
        }
        let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
        if !trimmed.isEmpty {
            let needle = trimmed.lowercased()
            items = items.filter {
                $0.title.lowercased().contains(needle) || $0.summary.lowercased().contains(needle)
            }
        }
        return items.sorted { ($0.publishedAt ?? .distantPast) > ($1.publishedAt ?? .distantPast) }
    }

    func article(id: String) -> CachedArticle? {
        cachedSnapshot.articles.first { $0.id == id }
    }

    func upsertArticles(_ items: [CachedArticle]) {
        var indexByID = Dictionary(uniqueKeysWithValues: cachedSnapshot.articles.enumerated().map { ($1.id, $0) })
        for item in items {
            if let index = indexByID[item.id] {
                cachedSnapshot.articles[index] = item
            } else {
                indexByID[item.id] = cachedSnapshot.articles.count
                cachedSnapshot.articles.append(item)
            }
        }
        persist()
    }

    func deleteArticle(id: String) {
        cachedSnapshot.articles.removeAll { $0.id == id }
        try? FileManager.default.removeItem(at: bodyURL(for: id))
        persist()
    }

    func applyState(articleId: String, isRead: Bool, isStarred: Bool, version: Int) {
        guard let index = cachedSnapshot.articles.firstIndex(where: { $0.id == articleId }) else { return }
        cachedSnapshot.articles[index].isRead = isRead
        cachedSnapshot.articles[index].isStarred = isStarred
        cachedSnapshot.articles[index].stateVersion = version
        persist()
    }

    func markRead(folderId: String? = nil, subscriptionId: String? = nil) {
        for index in cachedSnapshot.articles.indices {
            if let folderId, cachedSnapshot.articles[index].folderId != folderId { continue }
            if let subscriptionId, cachedSnapshot.articles[index].subscriptionId != subscriptionId { continue }
            cachedSnapshot.articles[index].isRead = true
        }
        persist()
    }

    func replace(with snapshot: Snapshot, preservingPending pending: [String: PendingMutation]) {
        var merged = snapshot
        merged.articles = merged.articles.map { article in
            guard let op = pending[article.id] else { return article }
            var updated = article
            if let isRead = op.isRead { updated.isRead = isRead }
            if let isStarred = op.isStarred { updated.isStarred = isStarred }
            return updated
        }
        cachedSnapshot = merged
        persist()
    }

    func upsertSubscription(_ subscription: Subscription) {
        if let index = cachedSnapshot.subscriptions.firstIndex(where: { $0.id == subscription.id }) {
            cachedSnapshot.subscriptions[index] = subscription
        } else {
            cachedSnapshot.subscriptions.append(subscription)
        }
        persist()
    }

    func deleteSubscription(id: String) {
        cachedSnapshot.subscriptions.removeAll { $0.id == id }
        persist()
    }

    func upsertFolder(_ folder: Folder) {
        if let index = cachedSnapshot.folders.firstIndex(where: { $0.id == folder.id }) {
            cachedSnapshot.folders[index] = folder
        } else {
            cachedSnapshot.folders.append(folder)
        }
        persist()
    }

    func deleteFolder(id: String) {
        cachedSnapshot.folders.removeAll { $0.id == id }
        persist()
    }

    func unreadCount() -> Int {
        cachedSnapshot.articles.filter { !$0.isRead }.count
    }

    // MARK: - Bodies

    func body(articleId: String) -> CachedBody? {
        guard let data = try? Data(contentsOf: bodyURL(for: articleId)) else { return nil }
        return try? JSONDecoder().decode(CachedBody.self, from: data)
    }

    func saveBody(_ body: CachedBody) {
        guard let data = try? JSONEncoder().encode(body) else { return }
        try? data.write(to: bodyURL(for: body.articleId), options: .atomic)
    }

    func cachedBodyIDs() -> Set<String> {
        let files = (try? FileManager.default.contentsOfDirectory(atPath: bodiesDirectory.path)) ?? []
        return Set(files.compactMap { $0.hasSuffix(".json") ? String($0.dropLast(5)) : nil })
    }

    // MARK: - Images

    /// Stable cache key for an authenticated asset URL.
    func imageURL(for absoluteURL: String) -> URL {
        let digest = SHA256Digest.hex(absoluteURL)
        return imagesDirectory.appendingPathComponent(digest + ".img")
    }

    func cachedImage(for absoluteURL: String) -> URL? {
        let url = imageURL(for: absoluteURL)
        return FileManager.default.fileExists(atPath: url.path) ? url : nil
    }

    func storeImage(_ data: Data, for absoluteURL: String) {
        try? data.write(to: imageURL(for: absoluteURL), options: .atomic)
    }

    // MARK: - Outbox

    func pendingOps() -> [PendingMutation] {
        guard let data = try? Data(contentsOf: outboxURL) else { return [] }
        return (try? JSONDecoder().decode([PendingMutation].self, from: data)) ?? []
    }

    func savePendingOps(_ ops: [PendingMutation]) {
        guard let data = try? JSONEncoder().encode(ops) else { return }
        try? data.write(to: outboxURL, options: .atomic)
    }

    // MARK: - Files

    private var outboxURL: URL { root.appendingPathComponent("outbox.json") }
    private func bodyURL(for id: String) -> URL { bodiesDirectory.appendingPathComponent("\(id).json") }

    private func persist() {
        guard let data = try? JSONEncoder().encode(cachedSnapshot) else { return }
        try? FileManager.default.createDirectory(at: root, withIntermediateDirectories: true)
        try? data.write(to: root.appendingPathComponent("snapshot.json"), options: .atomic)
    }
}

enum SHA256Digest {
    static func hex(_ value: String) -> String {
        SHA256.hash(data: Data(value.utf8)).map { String(format: "%02x", $0) }.joined()
    }
}
