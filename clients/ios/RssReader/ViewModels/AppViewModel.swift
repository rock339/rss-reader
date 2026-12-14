import Foundation

struct SelectedArticle {
    var article: CachedArticle
    var html: String
    var fulltextStatus: String
    var cached: Bool
}

struct UiState {
    var loggedIn = false
    var email = ""
    var baseURL = "http://localhost:8080"
    var articles: [CachedArticle] = []
    var subscriptions: [Subscription] = []
    var folders: [Folder] = []
    var selected: SelectedArticle?
    var selectedLoading = false
    var filter = "all"
    var query = ""
    var subscriptionId: String?
    var offline = false
    var syncing = false
    var pendingCount = 0
    var unreadCount = 0
    var loginBusy = false
    var fulltextBusy = false
    var error: String?
    var notice: String?
}

@MainActor
final class AppViewModel: ObservableObject {
    @Published private(set) var state = UiState()

    private let keychain: KeychainTokenStore
    private let api: APIClient
    private let store: OfflineStore
    private let sync: SyncService
    private var searchTask: Task<Void, Never>?

    init(
        keychain: KeychainTokenStore = KeychainTokenStore(),
        store: OfflineStore = OfflineStore(),
        apiClient: APIClient? = nil
    ) {
        self.keychain = keychain
        self.store = store

        let session = keychain.load()
        let fallback = URL(string: "http://localhost:8080")!
        let base = session.flatMap { URL(string: $0.baseURL) } ?? fallback
        let client = apiClient ?? APIClient(baseURL: base, token: session?.token)
        self.api = client
        self.sync = SyncService(api: client, store: store)

        if let session {
            state.loggedIn = true
            state.email = session.email
            state.baseURL = session.baseURL
        }
    }

    func bootstrapIfNeeded() async {
        guard state.loggedIn, state.articles.isEmpty else { return }
        await refresh()
    }

    // MARK: - Auth

    func login(baseURL: String, email: String, password: String, deviceName: String) {
        state.loginBusy = true
        state.error = nil
        let normalized = normalize(baseURL)
        Task {
            do {
                guard let url = URL(string: normalized) else {
                    throw APIError(status: 0, code: "invalid_base_url", detail: "服务器地址无效")
                }
                await api.update(baseURL: url, token: nil)
                let device = deviceName.trimmingCharacters(in: .whitespaces).isEmpty ? "ios" : deviceName
                let issued = try await api.createDeviceToken(email: email, password: password, deviceName: device)
                let session = Session(baseURL: normalized, email: email, token: issued.token, tokenId: issued.tokenId)
                try keychain.save(session)
                await api.update(baseURL: url, token: issued.token)
                try await sync.bootstrap()
                _ = try await sync.pullChanges()
                state.loggedIn = true
                state.email = email
                state.baseURL = normalized
                state.offline = false
                await reloadLocal()
                Task { await sync.prefetchBodies() }
            } catch {
                state.error = describe(error)
            }
            state.loginBusy = false
        }
    }

    func logout() {
        keychain.clear()
        state.loggedIn = false
        state.selected = nil
        state.pendingCount = 0
        // Offline cache is intentionally preserved after logout.
    }

    // MARK: - Sync

    func refresh(waitSeconds: Int = 0) async {
        guard state.loggedIn, !state.syncing else { return }
        state.syncing = true
        state.error = nil
        do {
            _ = await sync.flushOutbox()
            _ = try await sync.pullChanges(waitSeconds: waitSeconds)
            state.offline = false
            await reloadLocal()
        } catch let error as APIError where AuthPolicy.shouldClearCredentials(status: error.status, code: error.code) {
            keychain.clear()
            state.loggedIn = false
            state.error = AuthPolicy.message(status: error.status, code: error.code, fallback: error.detail)
        } catch {
            state.offline = true
            state.error = describe(error)
        }
        state.syncing = false
    }

    // MARK: - Filters and search

    func setFilter(_ filter: String) {
        state.filter = filter
        Task { await reloadLocal() }
    }

    func selectSubscription(_ subscriptionId: String?) {
        state.subscriptionId = subscriptionId
        state.selected = nil
        Task { await reloadLocal() }
    }

    func setQuery(_ query: String) {
        state.query = query
        searchTask?.cancel()
        searchTask = Task {
            try? await Task.sleep(nanoseconds: 300_000_000)
            guard !Task.isCancelled else { return }
            let trimmed = query.trimmingCharacters(in: .whitespacesAndNewlines)
            if trimmed.count >= 3 {
                do {
                    let results = try await sync.searchRemote(query: trimmed)
                    state.articles = results
                    state.offline = false
                } catch {
                    state.offline = true
                }
            } else {
                await reloadLocal()
            }
        }
    }

    // MARK: - Reading

    func openArticle(id: String) {
        let local = state.articles.first { $0.id == id }
        state.selected = local.map {
            SelectedArticle(article: $0, html: "", fulltextStatus: "", cached: true)
        }
        state.selectedLoading = true
        Task {
            do {
                let (article, body) = try await sync.detail(id: id)
                guard let article else {
                    state.error = "文章不存在"
                    state.selectedLoading = false
                    return
                }
                let html = body?.html ?? ""
                state.selected = SelectedArticle(
                    article: article,
                    html: html,
                    fulltextStatus: body?.fulltextStatus ?? "",
                    cached: body != nil
                )
                if !html.isEmpty {
                    let rendered = await sync.renderHTML(html)
                    state.selected?.html = rendered
                }
                state.offline = false
                if !article.isRead {
                    _ = await sync.enqueueState(articleId: id, isRead: true, isStarred: nil)
                    _ = await sync.flushOutbox()
                    await reloadLocal()
                }
            } catch {
                if state.selected == nil {
                    state.error = describe(error)
                } else {
                    state.offline = true
                }
            }
            state.selectedLoading = false
        }
    }

    func closeArticle() {
        state.selected = nil
    }

    func toggleStar(article: CachedArticle) {
        let target = !article.isStarred
        state.articles = state.articles.map { item in
            guard item.id == article.id else { return item }
            var updated = item
            updated.isStarred = target
            return updated
        }
        if var selected = state.selected, selected.article.id == article.id {
            selected.article.isStarred = target
            state.selected = selected
        }
        Task {
            state.pendingCount = await sync.enqueueState(articleId: article.id, isRead: nil, isStarred: target)
            let result = await sync.flushOutbox()
            state.pendingCount = result.queue.count
            state.offline = !result.dropped.isEmpty ? false : state.offline
            await reloadLocal()
        }
    }

    func toggleRead(article: CachedArticle) {
        let target = !article.isRead
        state.articles = state.articles.map { item in
            guard item.id == article.id else { return item }
            var updated = item
            updated.isRead = target
            return updated
        }
        if var selected = state.selected, selected.article.id == article.id {
            selected.article.isRead = target
            state.selected = selected
        }
        Task {
            state.pendingCount = await sync.enqueueState(articleId: article.id, isRead: target, isStarred: nil)
            let result = await sync.flushOutbox()
            state.pendingCount = result.queue.count
            await reloadLocal()
        }
    }

    func addSubscription(url: String) {
        guard !url.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty else { return }
        Task {
            state.syncing = true
            do {
                try await sync.addSubscription(url: url.trimmingCharacters(in: .whitespacesAndNewlines))
                state.notice = "订阅已添加，正在抓取"
                await reloadLocal()
                try? await Task.sleep(nanoseconds: 1_200_000_000)
                await refresh()
            } catch {
                state.error = describe(error)
            }
            state.syncing = false
        }
    }

    func requestFulltext() {
        guard let selected = state.selected, !state.fulltextBusy else { return }
        state.fulltextBusy = true
        state.error = nil
        Task {
            do {
                let job = try await sync.requestFulltext(articleId: selected.article.id)
                let finished = try await sync.awaitJob(id: job.id)
                if finished.status != "done" {
                    throw APIError(status: 0, code: "fulltext_failed", detail: "全文抓取失败，已保留原文")
                }
                let (article, body) = try await sync.detail(id: selected.article.id)
                let html = body?.html ?? ""
                state.selected = SelectedArticle(
                    article: article ?? selected.article,
                    html: await sync.renderHTML(html),
                    fulltextStatus: body?.fulltextStatus ?? "",
                    cached: true
                )
                await reloadLocal()
            } catch {
                state.error = describe(error)
            }
            state.fulltextBusy = false
        }
    }

    func imageURL(for pathOrURL: String) async -> URL? {
        await sync.cachedImage(for: pathOrURL)
    }

    func dismissBanner() {
        state.error = nil
        state.notice = nil
    }

    // MARK: - Local reload

    private func reloadLocal() async {
        let articles = await sync.localArticles(
            filter: state.filter,
            subscriptionId: state.subscriptionId,
            query: state.query
        )
        let subscriptions = await sync.subscriptions()
        let folders = await sync.folders()
        let unread = await sync.unreadCount()
        let pending = await sync.pendingCount()
        state.articles = articles
        state.subscriptions = subscriptions
        state.folders = folders
        state.unreadCount = unread
        state.pendingCount = pending
    }

    private func normalize(_ raw: String) -> String {
        var trimmed = raw.trimmingCharacters(in: .whitespacesAndNewlines)
        while trimmed.hasSuffix("/") { trimmed.removeLast() }
        if trimmed.hasPrefix("http://") || trimmed.hasPrefix("https://") { return trimmed }
        return "http://" + trimmed
    }

    private func describe(_ error: Error) -> String {
        if let apiError = error as? APIError { return apiError.detail }
        return error.localizedDescription
    }
}
