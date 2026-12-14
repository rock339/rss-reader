package com.rssreader.mobile.data

import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import kotlinx.serialization.DeserializationStrategy
import kotlinx.serialization.json.Json
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import java.io.IOException
import java.util.concurrent.TimeUnit

/** Error mapped from the server's application/problem+json envelope. */
class ApiException(val status: Int, val code: String, override val message: String) : IOException(message)

/**
 * Thin OkHttp wrapper over the /api/v1 contract. Device tokens are sent as
 * `Authorization: Bearer`, matching internal/server/authenticate.
 */
class ApiClient(
    baseUrl: String,
    token: String? = null,
    private val client: OkHttpClient = defaultHttpClient()
) {
    @Volatile
    var baseUrl: String = baseUrl

    @Volatile
    var token: String? = token

    val json = Json {
        ignoreUnknownKeys = true
        explicitNulls = false
        encodeDefaults = true
    }

    fun updateSession(baseUrl: String, token: String?) {
        this.baseUrl = baseUrl
        this.token = token
    }

    private fun apiUrl(path: String, query: Map<String, String?> = emptyMap()): HttpUrl {
        val root = baseUrl.trim().trimEnd('/')
        val built = (root + "/api/v1" + path).toHttpUrlOrNull()
            ?: throw ApiException(0, "invalid_base_url", "服务器地址无效：$baseUrl")
        val builder = built.newBuilder()
        for ((k, v) in query) {
            if (!v.isNullOrEmpty()) builder.addQueryParameter(k, v)
        }
        return builder.build()
    }

    /** Resolves a possibly relative asset/content URL against the configured host. */
    fun absoluteUrl(pathOrUrl: String): String {
        if (pathOrUrl.startsWith("http://") || pathOrUrl.startsWith("https://")) return pathOrUrl
        val root = baseUrl.trim().trimEnd('/')
        return if (pathOrUrl.startsWith("/")) root + pathOrUrl else "$root/$pathOrUrl"
    }

    private suspend fun execute(request: Request): String = withContext(Dispatchers.IO) {
        client.newCall(request).execute().use { res ->
            val text = res.body?.string().orEmpty()
            if (!res.isSuccessful) {
                val problem = runCatching { json.decodeFromString(ProblemDto.serializer(), text) }.getOrNull()
                throw ApiException(
                    status = res.code,
                    code = problem?.code ?: "http_${res.code}",
                    message = problem?.detail ?: problem?.title ?: "HTTP ${res.code}"
                )
            }
            text
        }
    }

    private fun builder(url: HttpUrl, method: String, body: String?): Request.Builder {
        val req = Request.Builder().url(url)
        val media = "application/json; charset=utf-8".toMediaType()
        when (method) {
            "GET" -> req.get()
            "POST" -> req.post((body ?: "{}").toRequestBody(media))
            "PATCH" -> req.patch((body ?: "{}").toRequestBody(media))
            "DELETE" -> req.delete()
            else -> req.get()
        }
        req.header("Accept", "application/json")
        token?.takeIf { it.isNotBlank() }?.let { req.header("Authorization", "Bearer $it") }
        return req
    }

    private suspend fun <T> call(
        method: String,
        path: String,
        body: String? = null,
        query: Map<String, String?> = emptyMap(),
        headers: Map<String, String> = emptyMap(),
        deserializer: DeserializationStrategy<T>
    ): T {
        val b = builder(apiUrl(path, query), method, body)
        headers.forEach { (k, v) -> b.header(k, v) }
        val text = execute(b.build())
        return json.decodeFromString(deserializer, text)
    }

    private suspend fun callUnit(method: String, path: String, body: String? = null) {
        execute(builder(apiUrl(path), method, body).build())
    }

    suspend fun createDeviceToken(email: String, password: String, deviceName: String): TokenResponse {
        val body = json.encodeToString(
            TokenRequest.serializer(),
            TokenRequest(email = email, password = password, name = deviceName)
        )
        return call("POST", "/auth/tokens", body = body, deserializer = TokenResponse.serializer())
    }

    suspend fun me(): UserDto = call("GET", "/me", deserializer = UserDto.serializer())

    // Account recovery. Mobile clients do not render the admin console, but the
    // endpoints are shared so a token issued from Web works here unchanged.
    suspend fun requestPasswordReset(email: String) = callUnit(
        "POST", "/auth/password-reset/request",
        json.encodeToString(PasswordResetRequest.serializer(), PasswordResetRequest(email = email))
    )

    suspend fun resetPassword(token: String, newPassword: String) = callUnit(
        "POST", "/auth/password-reset",
        json.encodeToString(
            PasswordResetComplete.serializer(),
            PasswordResetComplete(token = token, newPassword = newPassword)
        )
    )

    /** Admin-only; used by compatibility tests for the 403 permission contract. */
    suspend fun adminUsers(limit: Int = 50): ItemsDto<UserDto> = call(
        "GET", "/admin/users",
        query = mapOf("limit" to limit.toString()),
        deserializer = ItemsDto.serializer(UserDto.serializer())
    )

    suspend fun folders(): ItemsDto<FolderDto> =
        call("GET", "/folders", deserializer = ItemsDto.serializer(FolderDto.serializer()))

    suspend fun subscriptions(): ItemsDto<SubscriptionDto> =
        call("GET", "/subscriptions", deserializer = ItemsDto.serializer(SubscriptionDto.serializer()))

    suspend fun createSubscription(url: String): SubscriptionDto {
        val body = json.encodeToString(SubscriptionCreate.serializer(), SubscriptionCreate(url = url))
        return call("POST", "/subscriptions", body = body, deserializer = SubscriptionDto.serializer())
    }

    suspend fun refreshSubscription(id: String): JobDto =
        call("POST", "/subscriptions/$id/refresh", body = "{}", deserializer = JobDto.serializer())

    suspend fun articles(
        state: String = "all",
        subscriptionId: String? = null,
        folderId: String? = null,
        query: String? = null,
        ids: String? = null,
        cursor: String? = null,
        limit: Int = 100
    ): ArticlePageDto = call(
        "GET", "/articles",
        query = mapOf(
            "state" to state,
            "subscription_id" to subscriptionId,
            "folder_id" to folderId,
            "q" to query,
            "ids" to ids,
            "cursor" to cursor,
            "limit" to limit.toString()
        ),
        deserializer = ArticlePageDto.serializer()
    )

    suspend fun article(id: String): ArticleDto =
        call("GET", "/articles/$id", deserializer = ArticleDto.serializer())

    /**
     * Conditional article fetch. Returns null on HTTP 304 so the cached body can
     * be reused without a re-download.
     */
    suspend fun articleIfChanged(id: String, etag: String?): ArticleDto? = withContext(Dispatchers.IO) {
        val req = builder(apiUrl("/articles/$id"), "GET", null)
        if (!etag.isNullOrBlank()) req.header("If-None-Match", "\"" + etag.trim('"') + "\"")
        client.newCall(req.build()).execute().use { res ->
            if (res.code == 304) return@use null
            val text = res.body?.string().orEmpty()
            if (!res.isSuccessful) {
                val problem = runCatching { json.decodeFromString(ProblemDto.serializer(), text) }.getOrNull()
                throw ApiException(
                    status = res.code,
                    code = problem?.code ?: "http_${res.code}",
                    message = problem?.detail ?: problem?.title ?: "HTTP ${res.code}"
                )
            }
            json.decodeFromString(ArticleDto.serializer(), text)
        }
    }

    suspend fun patchState(
        articleId: String,
        mutationId: String,
        isRead: Boolean? = null,
        isStarred: Boolean? = null
    ): ArticleStateDto {
        val body = json.encodeToString(
            StatePatch.serializer(),
            StatePatch(mutationId = mutationId, isRead = isRead, isStarred = isStarred)
        )
        return call(
            "PATCH", "/articles/$articleId/state",
            body = body,
            headers = mapOf("Idempotency-Key" to mutationId),
            deserializer = ArticleStateDto.serializer()
        )
    }

    suspend fun bootstrap(snapshotId: String? = null, cursor: String? = null): BootstrapDto = call(
        "GET", "/sync/bootstrap",
        query = mapOf("snapshot_id" to snapshotId, "cursor" to cursor),
        deserializer = BootstrapDto.serializer()
    )

    suspend fun changes(sinceSeq: Long, limit: Int = 500, waitSeconds: Int = 0): ChangePageDto = call(
        "GET", "/sync/changes",
        query = mapOf(
            "since_seq" to sinceSeq.toString(),
            "limit" to limit.toString(),
            "wait" to if (waitSeconds > 0) waitSeconds.toString() else null
        ),
        deserializer = ChangePageDto.serializer()
    )

    suspend fun syncStatus(): SyncStatusDto =
        call("GET", "/sync/status", deserializer = SyncStatusDto.serializer())

    suspend fun requestFulltext(articleId: String): JobDto =
        call("POST", "/articles/$articleId/fulltext", body = "{}", deserializer = JobDto.serializer())

    suspend fun job(id: String): JobDto = call("GET", "/jobs/$id", deserializer = JobDto.serializer())

    suspend fun revokeToken(tokenId: String) = callUnit("DELETE", "/auth/tokens/$tokenId")

    suspend fun logout() = callUnit("POST", "/auth/logout")

    /** Fetches binary asset bytes (images served by /api/v1/assets/{id}). */
    suspend fun assetBytes(pathOrUrl: String): ByteArray = withContext(Dispatchers.IO) {
        val req = Request.Builder().url(absoluteUrl(pathOrUrl)).get()
        token?.takeIf { it.isNotBlank() }?.let { req.header("Authorization", "Bearer $it") }
        client.newCall(req.build()).execute().use { res ->
            if (!res.isSuccessful) throw ApiException(res.code, "asset_error", "HTTP ${res.code}")
            val body = res.body ?: throw ApiException(res.code, "asset_error", "空响应")
            // Matches the server-side 10 MiB asset ceiling.
            val bytes = body.bytes()
            if (bytes.size > 10 * 1024 * 1024) throw ApiException(413, "asset_too_large", "图片超过 10 MiB")
            bytes
        }
    }

    companion object {
        fun defaultHttpClient(): OkHttpClient = OkHttpClient.Builder()
            .connectTimeout(15, TimeUnit.SECONDS)
            .readTimeout(35, TimeUnit.SECONDS)
            .writeTimeout(20, TimeUnit.SECONDS)
            .retryOnConnectionFailure(true)
            .build()
    }
}
