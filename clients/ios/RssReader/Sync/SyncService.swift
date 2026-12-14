import Foundation

/// Orchestrates bootstrap -> incremental sync -> outbox replay -> body/image
/// prefetch. All storage access goes through OfflineStore.
actor SyncService {
    private let api: APIClient
    private let store: OfflineStore

    init(api: APIClient, store: OfflineStore) {
        self.api = api
        self.store = store
    }

    // MARK: - Bootstrap

    /// Paged snapshot. Articles are staged in memory and swapped in only after
    /// the last page, so an interrupted bootstrap keeps the previous cache.
    func bootstrap() async throws {
        var snapshotId: String?
        var cursor: String?
        var seq: Int64 = 0
        var subscriptions: [Subscription] = []
        var folders: [Folder] = []
        var staged: [CachedArticle] = []

        while true {
            let page = try await api.bootstrap(snapshotId: snapshotId, cursor: cursor)
            if snapshotId == nil {
                snapshotId = page.snapshotId
                seq = page.seq
                subscriptions = page.subscriptions
                folders = page.folders
            }
            staged.append(contentsOf: page.articles.map { SyncEngine.article(from: $0, existing: nil) })
            guard let next = page.nextCursor else { break }
            cursor = next
        }

        let pendingOps = await store.pendingOps()
        let pending = Dictionary(uniqueKeysWithValues: pendingOps.map { ($0.articleId, $0) })
        var snapshot = OfflineStore.Snapshot()
        snapshot.sinceSeq = seq
        snapshot.snapshotId = snapshotId
        snapshot.articles = staged
        snapshot.subscriptions = subscriptions
        snapshot.folders = folders
        await store.replace(with: snapshot, preservingPending: pending)
    }

    // MARK: - Incremental changes

    func pullChanges(waitSeconds: Int = 0) async throws -> Int {
        var applied = 0
        while true {
            let since = await store.snapshot().sinceSeq
            let page: ChangePage
            do {
                page = try await api.changes(sinceSeq: since, limit: 500, waitSeconds: waitSeconds)
            } catch let error as APIError where error.status == 410 && error.code == "sync_reset_required" {
                try await bootstrap()
                applied += 1
                continue
            }
            try await apply(page)
            applied += page.changes.count
            if !page.hasMore { break }
        }
        return applied
    }

    private func apply(_ page: ChangePage) async throws {
        let pendingArticles = Set(await store.pendingOps().map { $0.articleId })
        for change in page.changes {
            switch change.type {
            case "article":
                let existing = await store.article(id: change.id)
                if let merged = SyncEngine.apply(
                    articleChange: change,
                    existing: existing,
                    hasPending: pendingArticles.contains(change.id)
                ) {
                    await store.upsertArticles([merged])
                } else {
                    await store.deleteArticle(id: change.id)
                }
            case "article_state":
                guard let state = change.state, let existing = await store.article(id: state.articleId) else { continue }
                if let merged = SyncEngine.apply(
                    stateChange: state,
                    existing: existing,
                    hasPending: pendingArticles.contains(state.articleId)
                ) {
                    await store.upsertArticles([merged])
                }
            case "bulk_article_state":
                if let bulk = change.bulk {
                    await store.markRead(folderId: bulk.folderId, subscriptionId: bulk.subscriptionId)
                }
            case "subscription":
                if change.op == "delete" {
                    await store.deleteSubscription(id: change.id)
                } else if let subscription = change.subscription {
                    await store.upsertSubscription(subscription)
                }
            case "folder":
                if change.op == "delete" {
                    await store.deleteFolder(id: change.id)
                } else if let folder = change.folder {
                    await store.upsertFolder(folder)
                }
            default:
                continue
            }
        }
        var snapshot = await store.snapshot()
        snapshot.sinceSeq = page.nextSeq
        await store.saveSnapshot(snapshot)
    }

    // MARK: - Outbox

    func enqueueState(articleId: String, isRead: Bool?, isStarred: Bool?) async -> Int {
        let queue = await store.pendingOps()
        let updated = Outbox.enqueue(
            queue: queue,
            articleId: articleId,
            isRead: isRead,
            isStarred: isStarred,
            now: Date(),
            id: UUID().uuidString
        )
        await store.savePendingOps(updated)
        if let article = await store.article(id: articleId) {
            await store.applyState(
                articleId: articleId,
                isRead: isRead ?? article.isRead,
                isStarred: isStarred ?? article.isStarred,
                version: article.stateVersion
            )
        }
        return updated.count
    }

    func flushOutbox() async -> Outbox.FlushResult {
        let queue = await store.pendingOps()
        guard !queue.isEmpty else {
            return Outbox.FlushResult(queue: [], acked: [], dropped: [], stoppedOnAuth: false)
        }
        let result = await Outbox.flush(queue: queue) { op in
            let state = try await self.api.patchState(
                articleId: op.articleId,
                mutationID: op.id,
                isRead: op.isRead,
                isStarred: op.isStarred
            )
            await self.store.applyState(
                articleId: state.articleId,
                isRead: state.isRead,
                isStarred: state.isStarred,
                version: state.version
            )
        }
        await store.savePendingOps(result.queue)
        return result
    }

    func sync(waitSeconds: Int = 0) async throws {
        _ = await flushOutbox()
        _ = try await pullChanges(waitSeconds: waitSeconds)
    }

    // MARK: - Reads

    func localArticles(filter: String, subscriptionId: String?, query: String) async -> [CachedArticle] {
        await store.articles(filter: filter, subscriptionId: subscriptionId, query: query)
    }

    func subscriptions() async -> [Subscription] { await store.snapshot().subscriptions }

    func folders() async -> [Folder] { await store.snapshot().folders }

    func unreadCount() async -> Int { await store.unreadCount() }

    func pendingCount() async -> Int { await store.pendingOps().count }

    /// Loads a body from the network when possible and falls back to the cache
    /// (the offline read path). Re-throws only when nothing is cached.
    func detail(id: String, allowNetwork: Bool = true) async throws -> (CachedArticle?, CachedBody?) {
        var article = await store.article(id: id)
        var body = await store.body(articleId: id)
        guard allowNetwork else { return (article, body) }
        do {
            if let dto = try await api.articleIfChanged(id: id, etag: body?.contentEtag) {
                let cached = SyncEngine.article(from: dto, existing: article)
                await store.upsertArticles([cached])
                article = cached
                let newBody = SyncEngine.body(from: dto, now: Date())
                await store.saveBody(newBody)
                body = newBody
                await prefetchImages(html: newBody.html)
            }
        } catch {
            if article == nil || body == nil { throw error }
        }
        return (article, body)
    }

    func prefetchBodies(limit: Int = 15) async {
        let articles = await store.articles(filter: "all", subscriptionId: nil, query: "").prefix(limit)
        for article in articles {
            let body = await store.body(articleId: article.id)
            if !SyncEngine.bodyNeedsRefresh(article: article, body: body) { continue }
            do {
                _ = try await detail(id: article.id)
            } catch {
                return
            }
        }
    }

    func searchRemote(query: String) async throws -> [CachedArticle] {
        let page = try await api.articles(state: "all", query: query, limit: 100)
        let items = page.items.map { SyncEngine.article(from: $0, existing: nil) }
        await store.upsertArticles(items)
        return items
    }

    func addSubscription(url: String) async throws {
        _ = try await api.createSubscription(url: url)
        do {
            _ = try await pullChanges()
        } catch {
            // The subscription exists server-side; the next sync retries.
        }
    }

    func requestFulltext(articleId: String) async throws -> Job {
        try await api.requestFulltext(articleId: articleId)
    }

    func awaitJob(id: String, timeout: TimeInterval = 60) async throws -> Job {
        let deadline = Date().addingTimeInterval(timeout)
        var job = try await api.job(id: id)
        while job.status != "done" && job.status != "failed" && job.status != "dead" {
            if Date() > deadline {
                throw APIError(status: 0, code: "job_timeout", detail: "全文抓取超时")
            }
            try await Task.sleep(nanoseconds: 700_000_000)
            job = try await api.job(id: id)
        }
        return job
    }

    // MARK: - Images

    func cachedImage(for pathOrURL: String) async -> URL? {
        guard let absolute = await api.absoluteURL(for: pathOrURL) else { return nil }
        return await store.cachedImage(for: absolute.absoluteString)
    }

    func ensureImage(for pathOrURL: String) async -> URL? {
        guard let absolute = await api.absoluteURL(for: pathOrURL) else { return nil }
        if let cached = await store.cachedImage(for: absolute.absoluteString) { return cached }
        guard let data = try? await api.assetBytes(pathOrURL: pathOrURL) else { return nil }
        await store.storeImage(data, for: absolute.absoluteString)
        return await store.cachedImage(for: absolute.absoluteString)
    }

    func prefetchImages(html: String) async {
        let pattern = try? NSRegularExpression(
            pattern: "src\\s*=\\s*[\"']([^\"']+)[\"']",
            options: [.caseInsensitive]
        )
        let matches = pattern?.matches(in: html, range: NSRange(html.startIndex..., in: html)) ?? []
        for match in matches.prefix(20) {
            guard let range = Range(match.range(at: 1), in: html) else { continue }
            let src = String(html[range])
            guard src.contains("/api/v1/assets/") else { continue }
            _ = await ensureImage(for: src)
        }
    }

    /// Inlines cached images as data URIs so WKWebView can render an article
    /// with no network access.
    func renderHTML(_ html: String) async -> String {
        let pattern = try? NSRegularExpression(
            pattern: "src\\s*=\\s*[\"']([^\"']+)[\"']",
            options: [.caseInsensitive]
        )
        guard let matches = pattern?.matches(in: html, range: NSRange(html.startIndex..., in: html)), !matches.isEmpty else {
            return html
        }
        var output = ""
        var cursor = html.startIndex
        for match in matches {
            guard let full = Range(match.range, in: html),
                  let srcRange = Range(match.range(at: 1), in: html) else { continue }
            let src = String(html[srcRange])
            output += html[cursor..<full.lowerBound]
            if src.contains("/api/v1/assets/"),
               let fileURL = await ensureImage(for: src),
               let data = try? Data(contentsOf: fileURL) {
                output += "src=\"data:image/jpeg;base64,\(data.base64EncodedString())\""
            } else {
                output += String(html[full])
            }
            cursor = full.upperBound
        }
        output += html[cursor...]
        return output
    }
}
