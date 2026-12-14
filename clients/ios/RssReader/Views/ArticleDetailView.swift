import SwiftUI
import WebKit

struct ArticleDetailView: View {
    @EnvironmentObject private var viewModel: AppViewModel
    let selected: SelectedArticle
    @State private var webHeight: CGFloat = 240

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: DS.Space.s2) {
                HStack(spacing: DS.Space.s2) {
                    Button {
                        viewModel.closeArticle()
                    } label: {
                        Label("返回列表", systemImage: "chevron.left")
                            .font(.system(size: DS.FontSize.body))
                    }
                    .foregroundStyle(DS.ColorToken.accent)
                    .frame(minHeight: DS.Space.hitAreaMin)
                    .accessibilityIdentifier("detail_back")

                    Spacer()

                    if viewModel.state.pendingCount > 0 {
                        DsBadge(text: "\(viewModel.state.pendingCount) 待同步", highlighted: true)
                    }
                    if viewModel.state.offline {
                        DsBadge(text: "离线")
                    }
                }
                .padding(.horizontal, DS.Space.s4)

                Text(selected.article.title.isEmpty ? "(无标题)" : selected.article.title)
                    .font(.system(size: DS.FontSize.title, weight: .semibold))
                    .foregroundStyle(DS.ColorToken.textPrimary)
                    .padding(.horizontal, DS.Space.s4)

                HStack(spacing: DS.Space.s3) {
                    Text(selected.article.author.isEmpty ? "未知作者" : selected.article.author)
                    Text(DateFormatting.short(selected.article.publishedAt))
                    if let url = URL(string: selected.article.url), !selected.article.url.isEmpty {
                        Link("原文", destination: url)
                            .foregroundStyle(DS.ColorToken.accent)
                    }
                }
                .font(.system(size: DS.FontSize.caption))
                .foregroundStyle(DS.ColorToken.textMuted)
                .padding(.horizontal, DS.Space.s4)

                HStack(spacing: DS.Space.s2) {
                    Button {
                        viewModel.toggleStar(article: selected.article)
                    } label: {
                        Label(
                            selected.article.isStarred ? "取消收藏" : "收藏",
                            systemImage: selected.article.isStarred ? "star.fill" : "star"
                        )
                    }
                    .buttonStyle(DsSecondaryButtonStyle())
                    .accessibilityIdentifier("detail_star")

                    Button {
                        viewModel.toggleRead(article: selected.article)
                    } label: {
                        Text(selected.article.isRead ? "标记未读" : "标记已读")
                    }
                    .buttonStyle(DsSecondaryButtonStyle())
                    .accessibilityIdentifier("detail_read")

                    if selected.fulltextStatus != "available" {
                        Button {
                            viewModel.requestFulltext()
                        } label: {
                            Text(viewModel.state.fulltextBusy ? "抓取中…" : "抓取全文")
                        }
                        .buttonStyle(DsSecondaryButtonStyle())
                        .disabled(viewModel.state.fulltextBusy)
                        .accessibilityIdentifier("detail_fulltext")
                    }
                }
                .padding(.horizontal, DS.Space.s4)
                .padding(.vertical, DS.Space.s2)

                if viewModel.state.selectedLoading && selected.html.isEmpty {
                    ProgressView()
                        .frame(maxWidth: .infinity)
                        .padding(DS.Space.s6)
                }

                if selected.html.isEmpty {
                    Text("正文尚未缓存，联网后打开一次即可离线阅读。")
                        .font(.system(size: DS.FontSize.body))
                        .foregroundStyle(DS.ColorToken.textSecondary)
                        .padding(DS.Space.s4)
                } else {
                    ArticleWebView(html: selected.html, height: $webHeight)
                        .frame(height: webHeight)
                        .accessibilityIdentifier("detail_html")
                }

                if selected.cached {
                    Text("正文已缓存，可离线阅读")
                        .font(.system(size: DS.FontSize.caption))
                        .foregroundStyle(DS.ColorToken.textMuted)
                        .padding(.horizontal, DS.Space.s4)
                        .padding(.vertical, DS.Space.s4)
                }
            }
            .padding(.top, DS.Space.s2)
        }
        .background(DS.ColorToken.bgBase.ignoresSafeArea())
    }
}

/// Renders server-sanitized HTML. Images were rewritten to data: URIs by
/// SyncService.renderHTML, so the page renders with no network access.
struct ArticleWebView: UIViewRepresentable {
    let html: String
    @Binding var height: CGFloat

    func makeCoordinator() -> Coordinator {
        Coordinator(height: $height)
    }

    func makeUIView(context: Context) -> WKWebView {
        let webView = WKWebView()
        webView.isOpaque = false
        webView.backgroundColor = .clear
        webView.scrollView.isScrollEnabled = false
        webView.navigationDelegate = context.coordinator
        return webView
    }

    func updateUIView(_ webView: WKWebView, context: Context) {
        let document = """
        <html><head>
        <meta name="viewport" content="width=device-width, initial-scale=1">
        <style>\(DS.WebTheme.articleCSS)</style>
        </head><body>\(html)</body></html>
        """
        webView.loadHTMLString(document, baseURL: nil)
    }

    final class Coordinator: NSObject, WKNavigationDelegate {
        private let height: Binding<CGFloat>
        private var observation: NSKeyValueObservation?

        init(height: Binding<CGFloat>) {
            self.height = height
        }

        func webView(_ webView: WKWebView, didFinish navigation: WKNavigation!) {
            observation = webView.scrollView.observe(\.contentSize, options: [.new]) { [weak self] scrollView, _ in
                let measured = max(scrollView.contentSize.height, 1)
                DispatchQueue.main.async {
                    self?.height.wrappedValue = measured
                }
            }
        }
    }
}
