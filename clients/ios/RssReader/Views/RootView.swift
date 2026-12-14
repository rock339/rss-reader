import SwiftUI

struct RootView: View {
    @EnvironmentObject private var viewModel: AppViewModel

    var body: some View {
        Group {
            if !viewModel.state.loggedIn {
                LoginView()
            } else if let selected = viewModel.state.selected {
                ArticleDetailView(selected: selected)
            } else {
                TabView {
                    ArticleListView()
                        .tabItem { Label("文章", systemImage: "doc.text") }
                    SubscriptionListView()
                        .tabItem { Label("订阅", systemImage: "dot.radiowaves.left.and.right") }
                }
                .safeAreaInset(edge: .bottom) {
                    if let message = viewModel.state.error ?? viewModel.state.notice {
                        DsErrorBanner(message: message, onDismiss: viewModel.dismissBanner)
                    }
                }
            }
        }
        .background(DS.ColorToken.bgBase.ignoresSafeArea())
        .tint(DS.ColorToken.accent)
        .task { await viewModel.bootstrapIfNeeded() }
    }
}
