import Foundation

struct APIError: Error, LocalizedError, Equatable {
    let status: Int
    let code: String
    let detail: String

    var errorDescription: String? { detail }
}

/// Thin async/await client for the /api/v1 contract. Device tokens are sent as
/// `Authorization: Bearer`, matching internal/server.authenticate.
actor APIClient {
    private let urlSession: URLSession
    private let decoder: JSONDecoder
    private let encoder: JSONEncoder
    private var baseURL: URL
    private var token: String?

    init(baseURL: URL, token: String? = nil, urlSession: URLSession = .shared) {
        self.baseURL = baseURL
        self.token = token
        self.urlSession = urlSession

        let decoder = JSONDecoder()
        decoder.keyDecodingStrategy = .convertFromSnakeCase
        self.decoder = decoder

        let encoder = JSONEncoder()
        encoder.keyEncodingStrategy = .convertToSnakeCase
        self.encoder = encoder
    }

    func update(baseURL: URL, token: String?) {
        self.baseURL = baseURL
        self.token = token
    }

    func currentBaseURL() -> URL { baseURL }

    /// Resolves a possibly relative asset URL (content_html images look like
    /// `/api/v1/assets/{id}`) against the configured host.
    func absoluteURL(for pathOrURL: String) -> URL? {
        if pathOrURL.hasPrefix("http://") || pathOrURL.hasPrefix("https://") {
            return URL(string: pathOrURL)
        }
        let root = baseURL.absoluteString.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        return URL(string: root + (pathOrURL.hasPrefix("/") ? pathOrURL : "/" + pathOrURL))
    }

    // MARK: - Auth

    func createDeviceToken(email: String, password: String, deviceName: String) async throws -> TokenResponse {
        let body = try encoder.encode(TokenRequest(email: email, password: password, name: deviceName))
        return try await send(path: "/auth/tokens", method: "POST", body: body, authenticated: false)
    }

    func me() async throws -> User {
        try await send(path: "/me")
    }

    // MARK: - Account recovery

    /// Requests a reset link. The server always answers 202 so callers cannot
    /// probe which addresses exist.
    func requestPasswordReset(email: String) async throws {
        let body = try encoder.encode(PasswordResetRequest(email: email))
        let (data, status) = try await raw(path: "/auth/password-reset/request", method: "POST", body: body, authenticated: false)
        try ensureSuccess(data, status)
    }

    func resetPassword(token: String, newPassword: String) async throws {
        let body = try encoder.encode(PasswordResetComplete(token: token, newPassword: newPassword))
        let (data, status) = try await raw(path: "/auth/password-reset", method: "POST", body: body, authenticated: false)
        try ensureSuccess(data, status)
    }

    func logout() async throws {
        let (data, status) = try await raw(path: "/auth/logout", method: "POST", body: Data("{}".utf8))
        try ensureSuccess(data, status)
    }

    /// Admin-only; used by compatibility tests for the 403 permission contract.
    func adminUsers(limit: Int = 50) async throws -> [User] {
        let response: ItemsResponse<User> = try await send(path: "/admin/users", query: ["limit": String(limit)])
        return response.items
    }

    func revokeToken(tokenId: String) async throws {
        _ = try await raw(path: "/auth/tokens/\(tokenId)", method: "DELETE")
    }

    // MARK: - Subscriptions

    func folders() async throws -> [Folder] {
        let response: ItemsResponse<Folder> = try await send(path: "/folders")
        return response.items
    }

    func subscriptions() async throws -> [Subscription] {
        let response: ItemsResponse<Subscription> = try await send(path: "/subscriptions")
        return response.items
    }

    func createSubscription(url: String) async throws -> Subscription {
        let body = try encoder.encode(SubscriptionCreate(url: url))
        return try await send(path: "/subscriptions", method: "POST", body: body)
    }

    func refreshSubscription(id: String) async throws -> Job {
        try await send(path: "/subscriptions/\(id)/refresh", method: "POST", body: Data("{}".utf8))
    }

    // MARK: - Articles

    func articles(
        state: String = "all",
        subscriptionId: String? = nil,
        folderId: String? = nil,
        query: String? = nil,
        ids: String? = nil,
        cursor: String? = nil,
        limit: Int = 100
    ) async throws -> ArticlePage {
        var params: [String: String] = ["state": state, "limit": String(limit)]
        if let subscriptionId { params["subscription_id"] = subscriptionId }
        if let folderId { params["folder_id"] = folderId }
        if let query { params["q"] = query }
        if let ids { params["ids"] = ids }
        if let cursor { params["cursor"] = cursor }
        return try await send(path: "/articles", query: params)
    }

    /// Conditional fetch: returns nil on HTTP 304 so the cached body is reused.
    func articleIfChanged(id: String, etag: String?) async throws -> ArticleDetail? {
        let url = try makeURL(path: "/articles/\(id)", query: [:])
        var request = URLRequest(url: url)
        request.httpMethod = "GET"
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if let etag {
            request.setValue("\"\(etag.trimmingCharacters(in: CharacterSet(charactersIn: "\"")))\"", forHTTPHeaderField: "If-None-Match")
        }
        applyAuth(to: &request)
        let (data, response) = try await urlSession.data(for: request)
        guard let http = response as? HTTPURLResponse else {
            throw APIError(status: 0, code: "invalid_response", detail: "无效响应")
        }
        if http.statusCode == 304 { return nil }
        if !(200..<300).contains(http.statusCode) {
            throw problem(from: data, status: http.statusCode)
        }
        return try decoder.decode(ArticleDetail.self, from: data)
    }

    func patchState(articleId: String, mutationID: String, isRead: Bool?, isStarred: Bool?) async throws -> ArticleState {
        let body = try encoder.encode(StatePatch(mutationID: mutationID, isRead: isRead, isStarred: isStarred))
        return try await send(
            path: "/articles/\(articleId)/state",
            method: "PATCH",
            body: body,
            headers: ["Idempotency-Key": mutationID]
        )
    }

    func requestFulltext(articleId: String) async throws -> Job {
        try await send(path: "/articles/\(articleId)/fulltext", method: "POST", body: Data("{}".utf8))
    }

    func job(id: String) async throws -> Job {
        try await send(path: "/jobs/\(id)")
    }

    // MARK: - Sync

    func bootstrap(snapshotId: String? = nil, cursor: String? = nil) async throws -> BootstrapPage {
        var params: [String: String] = [:]
        if let snapshotId { params["snapshot_id"] = snapshotId }
        if let cursor { params["cursor"] = cursor }
        return try await send(path: "/sync/bootstrap", query: params)
    }

    func changes(sinceSeq: Int64, limit: Int = 500, waitSeconds: Int = 0) async throws -> ChangePage {
        var params: [String: String] = ["since_seq": String(sinceSeq), "limit": String(limit)]
        if waitSeconds > 0 { params["wait"] = String(waitSeconds) }
        return try await send(path: "/sync/changes", query: params)
    }

    func syncStatus() async throws -> SyncStatus {
        try await send(path: "/sync/status")
    }

    // MARK: - Assets

    func assetBytes(pathOrURL: String) async throws -> Data {
        guard let url = absoluteURL(for: pathOrURL) else {
            throw APIError(status: 0, code: "invalid_asset_url", detail: "图片地址无效")
        }
        var request = URLRequest(url: url)
        request.httpMethod = "GET"
        applyAuth(to: &request)
        let (data, response) = try await urlSession.data(for: request)
        guard let http = response as? HTTPURLResponse else {
            throw APIError(status: 0, code: "invalid_response", detail: "无效响应")
        }
        if !(200..<300).contains(http.statusCode) {
            throw problem(from: data, status: http.statusCode)
        }
        if data.count > 10 * 1024 * 1024 {
            throw APIError(status: 413, code: "asset_too_large", detail: "图片超过 10 MiB")
        }
        return data
    }

    // MARK: - Internals

    private func makeURL(path: String, query: [String: String]) throws -> URL {
        let root = baseURL.absoluteString.trimmingCharacters(in: CharacterSet(charactersIn: "/"))
        guard var components = URLComponents(string: root + "/api/v1" + path) else {
            throw APIError(status: 0, code: "invalid_base_url", detail: "服务器地址无效")
        }
        if !query.isEmpty {
            components.queryItems = query
                .sorted { $0.key < $1.key }
                .map { URLQueryItem(name: $0.key, value: $0.value) }
        }
        guard let url = components.url else {
            throw APIError(status: 0, code: "invalid_base_url", detail: "服务器地址无效")
        }
        return url
    }

    private func applyAuth(to request: inout URLRequest) {
        if let token, !token.isEmpty {
            request.setValue("Bearer \(token)", forHTTPHeaderField: "Authorization")
        }
    }

    private func raw(
        path: String,
        method: String = "GET",
        query: [String: String] = [:],
        body: Data? = nil,
        authenticated: Bool = true,
        headers: [String: String] = [:]
    ) async throws -> (Data, Int) {
        let url = try makeURL(path: path, query: query)
        var request = URLRequest(url: url)
        request.httpMethod = method
        request.setValue("application/json", forHTTPHeaderField: "Accept")
        if let body {
            request.httpBody = body
            request.setValue("application/json; charset=utf-8", forHTTPHeaderField: "Content-Type")
        }
        for (key, value) in headers {
            request.setValue(value, forHTTPHeaderField: key)
        }
        if authenticated {
            applyAuth(to: &request)
        }
        let (data, response) = try await urlSession.data(for: request)
        guard let http = response as? HTTPURLResponse else {
            throw APIError(status: 0, code: "invalid_response", detail: "无效响应")
        }
        return (data, http.statusCode)
    }

    private func send<T: Decodable>(
        path: String,
        method: String = "GET",
        query: [String: String] = [:],
        body: Data? = nil,
        authenticated: Bool = true,
        headers: [String: String] = [:]
    ) async throws -> T {
        let (data, status) = try await raw(
            path: path,
            method: method,
            query: query,
            body: body,
            authenticated: authenticated,
            headers: headers
        )
        if !(200..<300).contains(status) {
            throw problem(from: data, status: status)
        }
        return try decoder.decode(T.self, from: data)
    }

    private func ensureSuccess(_ data: Data, _ status: Int) throws {
        if !(200..<300).contains(status) {
            throw problem(from: data, status: status)
        }
    }

    private func problem(from data: Data, status: Int) -> APIError {        if let decoded = try? decoder.decode(Problem.self, from: data) {
            return APIError(
                status: status,
                code: decoded.code ?? "http_\(status)",
                detail: decoded.detail ?? decoded.title ?? "HTTP \(status)"
            )
        }
        return APIError(status: status, code: "http_\(status)", detail: "HTTP \(status)")
    }
}
