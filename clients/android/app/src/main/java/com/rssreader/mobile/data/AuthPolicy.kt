package com.rssreader.mobile.data

/**
 * Account-state rules shared by the ViewModel and unit tests. The server answers
 * 401 `unauthorized` for revoked sessions, disabled accounts and deleted
 * accounts alike, so the client must drop its cached credentials on any 401.
 */
object AuthPolicy {

    fun shouldClearCredentials(status: Int, code: String): Boolean =
        status == 401 || code == "unauthorized"

    /** 403 from admin endpoints means "signed in but not an admin". */
    fun isPermissionDenied(status: Int, code: String): Boolean =
        status == 403 || code == "forbidden"

    fun isResetTokenProblem(status: Int, code: String): Boolean =
        code == "reset_token_invalid" || code == "reset_token_used" ||
            status == 409 || status == 410

    fun message(status: Int, code: String, fallback: String): String = when {
        shouldClearCredentials(status, code) -> "登录已失效，请重新登录"
        isPermissionDenied(status, code) -> "没有权限执行该操作"
        code == "reset_token_used" -> "重置链接已使用，请重新申请"
        code == "reset_token_invalid" -> "重置链接无效或已过期"
        else -> fallback
    }
}
