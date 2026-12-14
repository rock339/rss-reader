package com.rssreader.mobile

import com.rssreader.mobile.data.ApiClient
import com.rssreader.mobile.data.ApiException
import com.rssreader.mobile.data.AuthPolicy
import kotlinx.coroutines.test.runTest
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

/**
 * Compatibility regression for the account/admin endpoints added on the server.
 * Runs on the JVM against MockWebServer; no emulator required.
 */
class AccountApiTest {

    private lateinit var server: MockWebServer

    @Before
    fun setUp() {
        server = MockWebServer()
        server.start()
    }

    @After
    fun tearDown() {
        server.shutdown()
    }

    private fun client(token: String? = null): ApiClient =
        ApiClient(server.url("/").toString().trimEnd('/'), token)

    private fun problem(status: Int, code: String, detail: String = "error"): MockResponse =
        MockResponse()
            .setResponseCode(status)
            .setHeader("Content-Type", "application/problem+json")
            .setBody("""{"status":$status,"code":"$code","detail":"$detail"}""")

    @Test
    fun `revoked or disabled account returns 401 and policy clears credentials`() = runTest {
        server.enqueue(problem(401, "unauthorized", "missing or invalid credentials"))

        val error = runCatching { client("stale-token").me() }.exceptionOrNull()

        assertTrue(error is ApiException)
        val apiError = error as ApiException
        assertEquals(401, apiError.status)
        assertEquals("unauthorized", apiError.code)
        assertTrue(AuthPolicy.shouldClearCredentials(apiError.status, apiError.code))
        assertTrue(AuthPolicy.isResetTokenProblem(apiError.status, apiError.code).not())
        assertEquals("登录已失效，请重新登录", AuthPolicy.message(apiError.status, apiError.code, "fallback"))
    }

    @Test
    fun `login for a disabled account surfaces 401`() = runTest {
        server.enqueue(problem(401, "unauthorized", "invalid email or password"))

        val error = runCatching {
            client().createDeviceToken("member@example.com", "member12345", "android")
        }.exceptionOrNull()

        assertEquals(401, (error as ApiException).status)
        assertTrue(AuthPolicy.shouldClearCredentials(401, "unauthorized"))
    }

    @Test
    fun `password reset request posts email without authorization`() = runTest {
        server.enqueue(MockResponse().setResponseCode(202).setBody("""{"status":"accepted"}"""))

        client().requestPasswordReset("member@example.com")

        val request = server.takeRequest()
        assertEquals("POST", request.method)
        assertEquals("/api/v1/auth/password-reset/request", request.path)
        assertNull(request.getHeader("Authorization"))
        assertTrue(request.body.readUtf8().contains("member@example.com"))
    }

    @Test
    fun `invalid reset token maps to 410 reset_token_invalid`() = runTest {
        server.enqueue(problem(410, "reset_token_invalid", "reset token is invalid or expired"))

        val error = runCatching {
            client().resetPassword("bad-token", "newpassword12345")
        }.exceptionOrNull()

        val apiError = error as ApiException
        assertEquals(410, apiError.status)
        assertEquals("reset_token_invalid", apiError.code)
        assertTrue(AuthPolicy.isResetTokenProblem(apiError.status, apiError.code))
        assertEquals("重置链接无效或已过期", AuthPolicy.message(apiError.status, apiError.code, "fallback"))
        assertFalse(AuthPolicy.shouldClearCredentials(apiError.status, apiError.code))
    }

    @Test
    fun `replayed reset token maps to 409 reset_token_used`() = runTest {
        server.enqueue(problem(409, "reset_token_used", "reset token has already been used"))

        val error = runCatching {
            client().resetPassword("used-token", "newpassword12345")
        }.exceptionOrNull()

        assertEquals(409, (error as ApiException).status)
        assertEquals("reset_token_used", error.code)
        assertEquals("重置链接已使用，请重新申请", AuthPolicy.message(error.status, error.code, "fallback"))
    }

    @Test
    fun `admin endpoint returns 403 for non-admin and does not clear credentials`() = runTest {
        server.enqueue(problem(403, "forbidden", "admin only"))

        val error = runCatching { client("member-token").adminUsers() }.exceptionOrNull()

        val apiError = error as ApiException
        assertEquals(403, apiError.status)
        assertEquals("forbidden", apiError.code)
        assertTrue(AuthPolicy.isPermissionDenied(apiError.status, apiError.code))
        assertFalse(AuthPolicy.shouldClearCredentials(apiError.status, apiError.code))
        assertEquals("没有权限执行该操作", AuthPolicy.message(apiError.status, apiError.code, "fallback"))
    }

    @Test
    fun `logout accepts 204 without a body`() = runTest {
        server.enqueue(MockResponse().setResponseCode(204))

        client("token").logout()

        val request = server.takeRequest()
        assertEquals("POST", request.method)
        assertEquals("/api/v1/auth/logout", request.path)
        assertEquals("Bearer token", request.getHeader("Authorization"))
    }
}
