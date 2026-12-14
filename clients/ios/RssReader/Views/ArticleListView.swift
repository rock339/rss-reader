import SwiftUI

struct ArticleListView: View {
    @EnvironmentObject private var viewModel: AppViewModel

    private var state: UiState { viewModel.state }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                VStack(spacing: DS.Space.s2) {
                    TextField("搜索标题 / 正文", text: Binding(
                        get: { viewModel.state.query },
                        set: { viewModel.setQuery($0) }
                    ))
                    .autocorrectionDisabled()
                    .dsField()
                    .accessibilityIdentifier("article_search")

                    Picker("筛选", selection: Binding(
                        get: { viewModel.state.filter },
                        set: { viewModel.setFilter($0) }
                    )) {
                        Text("全部").tag("all")
                        Text("未读").tag("unread")
                        Text("收藏").tag("starred")
                    }
                    .pickerStyle(.segmented)
                    .accessibilityIdentifier("article_filter")
                }
                .padding(.horizontal, DS.Space.s4)
                .padding(.vertical, DS.Space.s2)

                if state.articles.isEmpty {
                    VStack(alignment: .leading, spacing: DS.Space.s2) {
                        Text("没有文章")
                            .font(.system(size: DS.FontSize.subtitle, weight: .medium))
                            .foregroundStyle(DS.ColorToken.textPrimary)
                        Text(state.offline ? "当前离线，且本地没有缓存文章。" : "在「订阅」里粘贴一个 Feed URL 开始。")
                            .font(.system(size: DS.FontSize.body))
                            .foregroundStyle(DS.ColorToken.textSecondary)
                        Spacer()
                    }
                    .frame(maxWidth: .infinity, alignment: .leading)
                    .padding(DS.Space.s4)
                    .accessibilityIdentifier("article_empty")
                } else {
                    List {
                        ForEach(state.articles) { article in
                            ArticleRowView(article: article)
                                .listRowBackground(DS.ColorToken.bgBase)
                                .contentShape(Rectangle())
                                .onTapGesture { viewModel.openArticle(id: article.id) }
                        }
                    }
                    .listStyle(.plain)
                    .scrollContentBackground(.hidden)
                    .accessibilityIdentifier("article_list")
                }
            }
            .background(DS.ColorToken.bgBase.ignoresSafeArea())
            .navigationTitle("RSS")
            .toolbar {
                ToolbarItem(placement: .topBarLeading) {
                    HStack(spacing: DS.Space.s2) {
                        if state.offline { DsBadge(text: "离线") }
                        if state.pendingCount > 0 {
                            DsBadge(text: "\(state.pendingCount) 待同步", highlighted: true)
                        }
                        DsBadge(text: "\(state.unreadCount) 未读")
                    }
                }
                ToolbarItem(placement: .topBarTrailing) {
                    HStack(spacing: DS.Space.s2) {
                        Button {
                            Task { await viewModel.refresh() }
                        } label: {
                            Image(systemName: "arrow.clockwise")
                        }
                        .disabled(state.syncing)
                        .accessibilityIdentifier("topbar_refresh")
                        Button {
                            viewModel.logout()
                        } label: {
                            Image(systemName: "rectangle.portrait.and.arrow.right")
                        }
                        .accessibilityIdentifier("topbar_logout")
                    }
                }
            }
        }
    }
}

struct ArticleRowView: View {
    @EnvironmentObject private var viewModel: AppViewModel
    let article: CachedArticle

    var body: some View {
        HStack(alignment: .center, spacing: DS.Space.s2) {
            VStack(alignment: .leading, spacing: DS.Space.s1) {
                Text(article.title.isEmpty ? "(无标题)" : article.title)
                    .font(.system(size: DS.FontSize.subtitle, weight: .medium))
                    .foregroundStyle(article.isRead ? DS.ColorToken.textSecondary : DS.ColorToken.textPrimary)
                    .lineLimit(2)
                HStack(spacing: DS.Space.s3) {
                    Text(article.author.isEmpty ? "未知作者" : article.author)
                        .font(.system(size: DS.FontSize.caption))
                        .foregroundStyle(DS.ColorToken.textMuted)
                        .lineLimit(1)
                    Text(DateFormatting.short(article.publishedAt))
                        .font(.system(size: DS.FontSize.caption).monospacedDigit())
                        .foregroundStyle(DS.ColorToken.textMuted)
                }
            }
            Spacer(minLength: DS.Space.s1)
            Button {
                viewModel.toggleStar(article: article)
            } label: {
                Image(systemName: article.isStarred ? "star.fill" : "star")
                    .font(.system(size: DS.FontSize.subtitle))
                    .foregroundStyle(article.isStarred ? DS.ColorToken.accent : DS.ColorToken.textMuted)
                    .frame(width: DS.Space.hitAreaMin, height: DS.Space.hitAreaMin)
            }
            .buttonStyle(.plain)
            .accessibilityIdentifier("star_\(article.id)")
        }
        .padding(.vertical, DS.Space.s2)
    }
}
