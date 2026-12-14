import SwiftUI

struct LoginView: View {
    @EnvironmentObject private var viewModel: AppViewModel
    @State private var baseURL = "http://localhost:8080"
    @State private var email = ""
    @State private var password = ""
    @State private var deviceName = "ios"

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: DS.Space.s4) {
                Text("RSS Reader")
                    .font(.system(size: DS.FontSize.display, weight: .semibold))
                    .foregroundStyle(DS.ColorToken.textPrimary)
                Text("自托管、离线优先的阅读器")
                    .font(.system(size: DS.FontSize.body))
                    .foregroundStyle(DS.ColorToken.textSecondary)

                TextField("服务器地址", text: $baseURL)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.URL)
                    .dsField()
                    .accessibilityIdentifier("login_base_url")

                TextField("邮箱", text: $email)
                    .textInputAutocapitalization(.never)
                    .autocorrectionDisabled()
                    .keyboardType(.emailAddress)
                    .dsField()
                    .accessibilityIdentifier("login_email")

                SecureField("密码", text: $password)
                    .dsField()
                    .accessibilityIdentifier("login_password")

                TextField("设备名称", text: $deviceName)
                    .autocorrectionDisabled()
                    .dsField()
                    .accessibilityIdentifier("login_device")

                Button {
                    viewModel.login(
                        baseURL: baseURL,
                        email: email,
                        password: password,
                        deviceName: deviceName
                    )
                } label: {
                    Text(viewModel.state.loginBusy ? "登录中…" : "登录")
                }
                .buttonStyle(DsPrimaryButtonStyle())
                .disabled(viewModel.state.loginBusy)
                .accessibilityIdentifier("login_submit")

                if let error = viewModel.state.error {
                    Text(error)
                        .font(.system(size: DS.FontSize.body))
                        .foregroundStyle(DS.ColorToken.danger)
                        .accessibilityIdentifier("login_error")
                }

                Text("登录会为该设备签发独立令牌，可在服务端单独撤销。")
                    .font(.system(size: DS.FontSize.caption))
                    .foregroundStyle(DS.ColorToken.textMuted)
            }
            .padding(DS.Space.s6)
        }
        .background(DS.ColorToken.bgBase.ignoresSafeArea())
    }
}
