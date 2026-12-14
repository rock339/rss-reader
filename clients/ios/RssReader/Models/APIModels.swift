import Foundation

// Wire models for the /api/v1 contract implemented by internal/server.
// The decoder uses .convertFromSnakeCase, so `is_read` maps to `isRead`.

struct User: Codable, Identifiable, Equatable {
    let id: String
    let email: String
    let role: String
    let status: String
}

struct TokenResponse: Codable {
    let token: String
    let tokenId: String
    let expiresAt: String?
}

struct Folder: Codable, Identifiable, Equatable {
    let id: String
    let name: String
    let position: Int?
    let version: Int?
}

struct Subscription: Codable, Identifiable, Equatable {
    let id: String
    let sourceId: String?
    let folderId: String?
    let title: String
    let url: String
    let unreadCount: Int?
    let paused: Bool?
    let websubStatus: String?
    let fetchStatus: String?
}

struct ArticleSummary: Codable, Identifiable, Equatable {
    let id: String
    let subscriptionId: String?
    let folderId: String?
    let title: String
    let author: String
    let url: String
    let publishedAt: String?
    let fetchedAt: String?
    let summary: String
    let isRead: Bool
    let isStarred: Bool
    let stateVersion: Int
    let contentVersion: Int
    let hasAssets: Bool
}

struct ArticleDetail: Codable, Identifiable, Equatable {
    let id: String
    let subscriptionId: String?
    let folderId: String?
    let title: String
    let author: String
    let url: String
    let publishedAt: String?
    let fetchedAt: String?
    let summary: String
    let isRead: Bool
    let isStarred: Bool
    let stateVersion: Int
    let contentVersion: Int
    let hasAssets: Bool
    let contentHtml: String
    let contentText: String
    let contentEtag: String
    let fulltextStatus: String
}

struct ArticlePage: Codable {
    let items: [ArticleSummary]
    let nextCursor: String?
    let hasMore: Bool
    let serverSeq: Int64?
}

struct ArticleState: Codable, Equatable {
    let articleId: String
    let isRead: Bool
    let isStarred: Bool
    let version: Int
    let seq: Int64?
}

struct StatePatch: Codable {
    let mutationID: String
    let isRead: Bool?
    let isStarred: Bool?
}

struct BulkChange: Codable, Equatable {
    let scope: String
    let folderId: String?
    let subscriptionId: String?
    let effectiveBefore: String?
    let updated: Int
}

struct Change: Codable, Equatable {
    let seq: Int64
    let type: String
    let id: String
    let op: String
    let article: ArticleSummary?
    let state: ArticleState?
    let subscription: Subscription?
    let folder: Folder?
    let bulk: BulkChange?
}

struct ChangePage: Codable {
    let sinceSeq: Int64
    let nextSeq: Int64
    let hasMore: Bool
    let changes: [Change]
    let serverTime: String?
    let oldestRetainedSeq: Int64
}

struct BootstrapPage: Codable {
    let snapshotId: String
    let seq: Int64
    let generatedAt: String?
    let oldestRetainedSeq: Int64
    let folders: [Folder]
    let subscriptions: [Subscription]
    let articles: [ArticleSummary]
    let nextCursor: String?
}

struct SyncStatus: Codable {
    let currentSeq: Int64
    let oldestRetainedSeq: Int64
    let snapshotTtlSeconds: Int?
}

struct Job: Codable, Identifiable {
    let id: String
    let kind: String
    let status: String
}

struct ItemsResponse<T: Decodable>: Decodable {
    let items: [T]
    let total: Int?
}

struct Problem: Codable {
    let type: String?
    let title: String?
    let status: Int?
    let detail: String?
    let code: String?
}

struct TokenRequest: Codable {
    let email: String
    let password: String
    let name: String
}

struct SubscriptionCreate: Codable {
    let url: String
}

struct PasswordResetRequest: Codable {
    let email: String
}

struct PasswordResetComplete: Codable {
    let token: String
    let newPassword: String
}
