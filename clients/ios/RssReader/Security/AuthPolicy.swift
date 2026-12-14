import Foundation

/// Account-state rules shared by the ViewModel and unit tests. The server
/// answers 401 `unauthorized` for revoked sessions and disabled/deleted
/// accounts alike, so cached credentials must be dropped on any 401.
enum AuthPolicy {

    static func shouldClearCredentials(status: Int, code: String) -> Bool {
        status == 401 || code == "unauthorized"
    }

    static func isPermissionDenied(status: Int, code: String) -> Bool {
        status == 403 || code == "forbidden"
    }

    static func isResetTokenProblem(status: Int, code: String) -> Bool {
        code == "reset_token_invalid" || code == "reset_token_used" || status == 409 || status == 410
    }

    static func message(status: Int, code: String, fallback: String) -> String {
        if shouldClearCredentials(status: status, code: code) { return "登录已失效，请重新登录" }
        if isPermissionDenied(status: status, code: code) { return "没有权限执行该操作" }
        switch code {
        case "reset_token_used": return "重置链接已使用，请重新申请"
        case "reset_token_invalid": return "重置链接无效或已过期"
        default: return fallback
        }
    }
}
