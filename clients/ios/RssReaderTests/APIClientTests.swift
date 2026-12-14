import XCTest
@testable import RssReader

/// URLProtocol stub so APIClient tests never touch the network.
final class StubURLProtocol: URLProtocol {
    static var handler: ((URLRequest) throws -> (HTTPURLResponse, Data))?
    static var requests: [URLRequest] = []

    override class func canInit(with request: URLRequest) -> Bool { true }
    override class func canonicalRequest(for request: URLRequest) -> URLRequest { request }

    override func startLoading() {
        Self.requests.append(request)
        guard let handler = Self.handler else {
            client?.urlProtocol(self, didFailWithError: URLError(.badServerResponse))
            return
        }
        do {
            let (response, data) = try handler(request)
            client?.urlProtocol(self, didReceive: response, cacheStoragePolicy: .notAllowed)
            client?.urlProtocol(self, didLoad: data)
            client?.urlProtocolDidFinishQuitting()
        } catch {
            client?.urlProtocol(self, didFailWithError: error)
        }
    }

    override func stopLoading() {}
}

final class APIClientTests: XCTestCase {
    private var session: URLSession!
    private var client: APIClient!

    override func setUp() {
        super.setUp()
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [StubURLProtocol.self]
        session = URLSession(configuration: configuration)
        client = APIClient(baseURL: URL(string: "https://rss.example.com")!, urlSession: session)
        StubURLProtocol.requests = []
    }

    override func tearDown() {
        StubURLProtocol.handler = nil
        StubURLProtocol.requests = []
        session = nil
        client = nil
        super.tearDown()
    }

    private func stub(status: Int, body: String, headers: [String: String] = [:]) {
        StubURLProtocol.handler = { request in
            let response = HTTPURLResponse(
                url: request.url!,
                statusCode: status,
                httpVersion: "HTTP/1.1",
                headerFields: headers
            )!
            return (response, Data(body.utf8))
        }
    }

    func testCreateDeviceTokenPostsJSONWithoutAuthorization() async throws {
        stub(status: 201, body: #"{"token":"tok-1","token_id":"tid-1","expires_at":"2027-01-01T00:00:00Z"}"#)

        let issued = try await client.createDeviceToken(
            email: "admin@example.com",
            password: "admin12345",
            deviceName: "ios"
        )

        XCTAssertEqual(issued.token, "tok-1")
        XCTAssertEqual(issued.tokenId, "tid-1")
        let request = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(request.url?.path, "/api/v1/auth/tokens")
        XCTAssertEqual(request.httpMethod, "POST")
        XCTAssertNil(request.value(forHTTPHeaderField: "Authorization"))
        let body = try XCTUnwrap(request.httpBody)
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: body) as? [String: Any])
        XCTAssertEqual(json["email"] as? String, "admin@example.com")
        XCTAssertEqual(json["name"] as? String, "ios")
    }

    func testAuthenticatedRequestSendsBearerToken() async throws {
        stub(status: 200, body: #"{"id":"u1","email":"admin@example.com","role":"admin","status":"active"}"#)
        await client.update(baseURL: URL(string: "https://rss.example.com")!, token: "tok-1")

        let user = try await client.me()

        XCTAssertEqual(user.email, "admin@example.com")
        let request = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer tok-1")
    }

    func testProblemJSONMapsToAPIError() async {
        stub(status: 429, body: #"{"title":"Too Many Requests","status":429,"detail":"too many requests","code":"rate_limited"}"#)
        do {
            _ = try await client.syncStatus()
            XCTFail("expected APIError")
        } catch let error as APIError {
            XCTAssertEqual(error.status, 429)
            XCTAssertEqual(error.code, "rate_limited")
            XCTAssertEqual(error.detail, "too many requests")
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testArticleIfChangedReturnsNilOn304() async throws {
        stub(status: 304, body: "")
        let detail = try await client.articleIfChanged(id: "a1", etag: "etag-1")
        XCTAssertNil(detail)
        let request = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(request.value(forHTTPHeaderField: "If-None-Match"), "\"etag-1\"")
    }

    func testChangesSendsSyncCursorAndLimit() async throws {
        stub(status: 200, body: #"{"since_seq":42,"next_seq":42,"has_more":false,"changes":[],"oldest_retained_seq":1}"#)

        let page = try await client.changes(sinceSeq: 42, limit: 500, waitSeconds: 0)

        XCTAssertEqual(page.sinceSeq, 42)
        let request = try XCTUnwrap(StubURLProtocol.requests.first)
        let components = try XCTUnwrap(URLComponents(url: request.url!, resolvingAgainstBaseURL: false))
        let query = Dictionary(uniqueKeysWithValues: (components.queryItems ?? []).map { ($0.name, $0.value ?? "") })
        XCTAssertEqual(query["since_seq"], "42")
        XCTAssertEqual(query["limit"], "500")
        XCTAssertNil(query["wait"])
    }

    func testPatchStateUsesMutationIdAsIdempotencyKey() async throws {
        stub(status: 200, body: #"{"article_id":"a1","is_read":true,"is_starred":false,"version":2,"seq":9}"#)

        let state = try await client.patchState(
            articleId: "a1",
            mutationID: "m-1",
            isRead: true,
            isStarred: nil
        )

        XCTAssertEqual(state.isRead, true)
        let request = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(request.httpMethod, "PATCH")
        XCTAssertEqual(request.value(forHTTPHeaderField: "Idempotency-Key"), "m-1")
        let body = try XCTUnwrap(request.httpBody)
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: body) as? [String: Any])
        XCTAssertEqual(json["mutation_id"] as? String, "m-1")
        XCTAssertEqual(json["is_read"] as? Bool, true)
    }
}
