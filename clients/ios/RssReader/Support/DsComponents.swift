import SwiftUI

struct DsFieldStyle: ViewModifier {
    func body(content: Content) -> some View {
        content
            .font(.system(size: DS.FontSize.body))
            .foregroundStyle(DS.ColorToken.textPrimary)
            .padding(.horizontal, DS.Space.s3)
            .frame(minHeight: DS.Space.hitAreaMin)
            .background(DS.ColorToken.surface1)
            .clipShape(RoundedRectangle(cornerRadius: DS.Radius.r2))
            .overlay(
                RoundedRectangle(cornerRadius: DS.Radius.r2)
                    .stroke(DS.ColorToken.border, lineWidth: 1)
            )
    }
}

struct DsPrimaryButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: DS.FontSize.body, weight: .medium))
            .foregroundStyle(DS.ColorToken.bgBase)
            .frame(maxWidth: .infinity, minHeight: DS.Space.hitAreaMin)
            .background(DS.ColorToken.accent.opacity(configuration.isPressed ? 0.85 : 1))
            .clipShape(RoundedRectangle(cornerRadius: DS.Radius.r2))
    }
}

struct DsSecondaryButtonStyle: ButtonStyle {
    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.system(size: DS.FontSize.body, weight: .medium))
            .foregroundStyle(DS.ColorToken.textPrimary)
            .frame(minHeight: DS.Space.hitAreaMin)
            .padding(.horizontal, DS.Space.s3)
            .background(DS.ColorToken.surface2.opacity(configuration.isPressed ? 0.8 : 1))
            .clipShape(RoundedRectangle(cornerRadius: DS.Radius.r2))
            .overlay(
                RoundedRectangle(cornerRadius: DS.Radius.r2)
                    .stroke(DS.ColorToken.border, lineWidth: 1)
            )
    }
}

extension View {
    func dsField() -> some View { modifier(DsFieldStyle()) }
}

struct DsBadge: View {
    let text: String
    var highlighted = false

    var body: some View {
        Text(text)
            .font(.system(size: DS.FontSize.caption))
            .foregroundStyle(highlighted ? DS.ColorToken.accent : DS.ColorToken.textSecondary)
            .padding(.horizontal, DS.Space.s2)
            .padding(.vertical, DS.Space.s1)
            .background(highlighted ? DS.ColorToken.accentSoft : DS.ColorToken.surface2)
            .clipShape(RoundedRectangle(cornerRadius: DS.Radius.r1))
    }
}

struct DsErrorBanner: View {
    let message: String
    let onDismiss: () -> Void

    var body: some View {
        HStack(spacing: DS.Space.s2) {
            Text(message)
                .font(.system(size: DS.FontSize.caption))
                .foregroundStyle(DS.ColorToken.textSecondary)
            Spacer(minLength: DS.Space.s2)
            Button("知道了", action: onDismiss)
                .font(.system(size: DS.FontSize.caption))
                .foregroundStyle(DS.ColorToken.accent)
        }
        .padding(.horizontal, DS.Space.s4)
        .padding(.vertical, DS.Space.s2)
        .background(DS.ColorToken.surface2)
    }
}
