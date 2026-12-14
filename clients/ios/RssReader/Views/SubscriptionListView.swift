import SwiftUI

struct SubscriptionListView: View {
    @EnvironmentObject private var viewModel: AppViewModel
    @State private var newURL = ""

    private var state: UiState { viewModel.state }

    var body: some View {
        NavigationStack {
            VStack(spacing: 0) {
                HStack(spacing: DS.Space.s2) {
                    TextField("https://example.com/feed.xml", text: $newURL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .keyboardType(.URL)
                        .dsField()
                        .accessibilityIdentifier("subscription_url")
                    Button("订阅") {
                        viewModel.addSubscription(url: newURL)
                        newURL = ""
                    }
                    .buttonStyle(DsSecondaryButtonStyle())
                    .disabled(state.syncing)
                    .accessibilityIdentifier("subscription_add")
                }
                .padding(.horizontal, DS.Space.s4)
                .padding(.vertical, DS.Space.s2)

                List {
                    Button {
                        viewModel.selectSubscription(nil)
                    } label: {
                        HStack {
                            Text("全部订阅 · \(state.unreadCount) 未读")
                                .font(.system(size: DS.FontSize.body))
                                .foregroundStyle(DS.ColorToken.textPrimary)
                            Spacer()
                            if state.subscriptionId == nil {
                                Image(systemName: "checkmark")
                                    .foregroundStyle(DS.ColorToken.accent)
                            }
                        }
                    }
                    .listRowBackground(DS.ColorToken.bgBase)

                    ForEach(state.subscriptions) { subscription in
                        Button {
                            viewModel.selectSubscription(subscription.id)
                        } label: {
                            HStack(spacing: DS.Space.s2) {
                                VStack(alignment: .leading, spacing: DS.Space.s1) {
                                    Text(subscription.title.isEmpty ? subscription.url : subscription.title)
                                        .font(.system(size: DS.FontSize.body))
                                        .foregroundStyle(DS.ColorToken.textPrimary)
                                        .lineLimit(1)
                                    Text(subtitle(for: subscription))
                                        .font(.system(size: DS.FontSize.caption))
                                        .foregroundStyle(DS.ColorToken.textMuted)
                                }
                                Spacer()
                                if state.subscriptionId == subscription.id {
                                    Image(systemName: "checkmark")
                                        .foregroundStyle(DS.ColorToken.accent)
                                }
                            }
                        }
                        .listRowBackground(DS.ColorToken.bgBase)
                    }
                }
                .listStyle(.plain)
                .scrollContentBackground(.hidden)
                .accessibilityIdentifier("subscription_list")
            }
            .background(DS.ColorToken.bgBase.ignoresSafeArea())
            .navigationTitle("订阅")
        }
    }

    private func subtitle(for subscription: Subscription) -> String {
        let unread = subscription.unreadCount ?? 0
        if subscription.websubStatus == "active" {
            return "实时 · \(unread) 未读"
        }
        return "\(unread) 未读"
    }
}
