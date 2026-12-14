import Foundation
import Security

struct Session: Codable, Equatable {
    var baseURL: String
    var email: String
    var token: String
    var tokenId: String
}

enum KeychainError: Error {
    case unexpectedStatus(OSStatus)
}

/// Device tokens are stored in the iOS Keychain (generic password item), not in
/// UserDefaults, so they are protected at rest and excluded from backups unless
/// the device is unlocked.
final class KeychainTokenStore {
    private let service: String
    private let account = "session"

    init(service: String = "com.rssreader.mobile.session") {
        self.service = service
    }

    func save(_ session: Session) throws {
        let data = try JSONEncoder().encode(session)
        var query = baseQuery()
        SecItemDelete(query as CFDictionary)
        query[kSecValueData as String] = data
        query[kSecAttrAccessible as String] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        let status = SecItemAdd(query as CFDictionary, nil)
        guard status == errSecSuccess else {
            throw KeychainError.unexpectedStatus(status)
        }
    }

    func load() -> Session? {
        var query = baseQuery()
        query[kSecReturnData as String] = true
        query[kSecMatchLimit as String] = kSecMatchLimitOne
        var item: CFTypeRef?
        let status = SecItemCopyMatching(query as CFDictionary, &item)
        guard status == errSecSuccess, let data = item as? Data else { return nil }
        return try? JSONDecoder().decode(Session.self, from: data)
    }

    func clear() {
        SecItemDelete(baseQuery() as CFDictionary)
    }

    private func baseQuery() -> [String: Any] {
        [
            kSecClass as String: kSecClassGenericPassword,
            kSecAttrService as String: service,
            kSecAttrAccount as String: account
        ]
    }
}
