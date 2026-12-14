import XCTest
@testable import RssReader

/// Compatibility regression for the account/admin endpoints added on the
/// server: 401 must clear credentials, 403 must not, reset-token errors map to
/// their stable codes. Uses the URLProtocol stub from APIClientTests.
final class AccountFlowTests: XCTestCase {
    private var session: URLSession!
    private var client: APIClient!

    override func setUp() {
        super.setUp()
        let configuration = URLSessionConfiguration.ephemeral
        configuration.protocolClasses = [StubURLProtocol.self]
        session = URLSession(configuration: configuration)
        client = APIClient(baseURL: URL(string: "https://rss.example.com")!, token: "stale-token", urlSession: session)
        StubURLProtocol.requests = []
    }

    override func tearDown() {
        StubURLProtocol.handler = nil
        StubURLProtocol.requests = []
        session = nil
        client = nil
        super.tearDown()
    }

    private func stub(status: Int, body: String) {
        StubURLProtocol.handler = { request in
            let response = HTTPURLResponse(
                url: request.url!,
                statusCode: status,
                httpVersion: "HTTP/1.1",
                headerFields: ["Content-Type": "application/problem+json"]
            )!
            return (response, Data(body.utf8))
        }
    }

    func testUnauthorizedClearsCredentials() async {
        stub(status: 401, body: #"{"status":401,"code":"unauthorized","detail":"missing or invalid credentials"}"#)
        do {
            _ = try await client.me()
            XCTFail("expected 401")
        } catch let error as APIError {
            XCTAssertEqual(error.status, 401)
            XCTAssertEqual(error.code, "unauthorized")
            XCTAssertTrue(AuthPolicy.shouldClearCredentials(status: error.status, code: error.code))
            XCTAssertFalse(AuthPolicy.isPermissionDenied(status: error.status, code: error.code))
            XCTAssertEqual(AuthPolicy.message(status: error.status, code: error.code, fallback: "x"), "登录已失效，请重新登录")
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testAdminEndpointReturnsForbiddenWithoutClearingCredentials() async {
        stub(status: 403, body: #"{"status":403,"code":"forbidden","detail":"admin only"}"#)
        do {
            _ = try await client.adminUsers()
            XCTFail("expected 403")
        } catch let error as APIError {
            XCTAssertEqual(error.status, 403)
            XCTAssertEqual(error.code, "forbidden")
            XCTAssertTrue(AuthPolicy.isPermissionDenied(status: error.status, code: error.code))
            XCTAssertFalse(AuthPolicy.shouldClearCredentials(status: error.status, code: error.code))
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testPasswordResetRequestHasNoAuthorizationHeader() async throws {
        stub(status: 202, body: #"{"status":"accepted"}"#)
        try await client.requestPasswordReset(email: "member@example.com")

        let request = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(request.httpMethod, "POST")
        XCTAssertEqual(request.url?.path, "/api/v1/auth/password-reset/request")
        XCTAssertNil(request.value(forHTTPHeaderField: "Authorization"))
        let body = try XCTUnwrap(request.httpBody)
        let json = try XCTUnwrap(JSONSerialization.jsonObject(with: body) as? [String: Any])
        XCTAssertEqual(json["email"] as? String, "member@example.com")
    }

    func testInvalidResetTokenMapsTo410() async {
        stub(status: 410, body: #"{"status":410,"code":"reset_token_invalid","detail":"reset token is invalid or expired"}"#)
        do {
            try await client.resetPassword(token: "bad", newPassword: "newpassword12345")
            XCTFail("expected 410")
        } catch let error as APIError {
            XCTAssertEqual(error.status, 410)
            XCTAssertEqual(error.code, "reset_token_invalid")
            XCTAssertTrue(AuthPolicy.isResetTokenProblem(status: error.status, code: error.code))
            XCTAssertFalse(AuthPolicy.shouldClearCredentials(status: error.status, code: error.code))
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testReplayedResetTokenMapsTo409() async {
        stub(status: 409, body: #"{"status":409,"code":"reset_token_used","detail":"reset token has already been used"}"#)
        do {
            try await client.resetPassword(token: "used", newPassword: "newpassword12345")
            XCTFail("expected 409")
        } catch let error as APIError {
            XCTAssertEqual(error.status, 409)
            XCTAssertEqual(error.code, "reset_token_used")
            XCTAssertEqual(AuthPolicy.message(status: error.status, code: error.code, fallback: "x"), "重置链接已使用，请重新申请")
        } catch {
            XCTFail("unexpected error: \(error)")
        }
    }

    func testLogoutSendsBearerToken() async throws {
        stub(status: 204, body: "")
        try await client.logout()

        let request = try XCTUnwrap(StubURLProtocol.requests.first)
        XCTAssertEqual(request.httpMethod, "POST")
        XCTAssertEqual(request.url?.path, "/api/v1/auth/logout")
        XCTAssertEqual(request.value(forHTTPHeaderField: "Authorization"), "Bearer stale-token")
    }
}
