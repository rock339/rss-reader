import SwiftUI

/// Design tokens mirroring the team's --ds-* CSS variables
/// (frontend-ui-spec.md). Views must use these instead of literal colors,
/// spacing, radii or font sizes. No gradients, glass effects or 3D transforms.
enum DS {
    enum ColorToken {
        static let bgBase = Color(dsHex: 0x121418)
        static let surface1 = Color(dsHex: 0x1B1E24)
        static let surface2 = Color(dsHex: 0x252931)
        static let surfaceHover = Color(dsHex: 0x2B3038)
        static let textPrimary = Color(dsHex: 0xE6E8EC)
        static let textSecondary = Color(dsHex: 0xAEB4BE)
        static let textMuted = Color(dsHex: 0x8A919D)
        static let border = Color(dsHex: 0x2B3038)
        static let borderStrong = Color(dsHex: 0x363C46)
        static let accent = Color(dsHex: 0x3A9AFF)
        static let accentSoft = Color(dsHex: 0x142A41)
        static let danger = Color(dsHex: 0xE5484D)

        // Light theme values are fixed by the spec.
        static let lightBgBase = Color(dsHex: 0xF6F7F9)
        static let lightSurface = Color(dsHex: 0xFFFFFF)
        static let lightTextPrimary = Color(dsHex: 0x171A1F)
        static let lightTextSecondary = Color(dsHex: 0x5F6672)
        static let lightAccent = Color(dsHex: 0x1688F8)

        // Hex strings consumed by the WKWebView stylesheet (single source).
        static let textPrimaryHex = "#E6E8EC"
        static let bgBaseHex = "#121418"
        static let accentHex = "#3A9AFF"
    }

    enum Space {
        static let s1: CGFloat = 4
        static let s2: CGFloat = 8
        static let s3: CGFloat = 12
        static let s4: CGFloat = 16
        static let s6: CGFloat = 24
        static let s8: CGFloat = 32
        static let s10: CGFloat = 40
        static let s12: CGFloat = 48
        static let hitAreaMin: CGFloat = 44
        static let topbarControl: CGFloat = 40
    }

    enum Radius {
        static let r1: CGFloat = 4
        static let r2: CGFloat = 8
        static let r3: CGFloat = 12
        static let r4: CGFloat = 16
    }

    enum FontSize {
        static let caption: CGFloat = 12
        static let body: CGFloat = 14
        static let subtitle: CGFloat = 16
        static let title: CGFloat = 20
        static let display: CGFloat = 32
    }

    enum WebTheme {
        /// Stylesheet injected into the article WKWebView. Values reference the
        /// token hex strings so the article view stays on the same palette.
        static let articleCSS = """
        body {
          font-family: -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif;
          font-size: 16px;
          line-height: 1.5;
          color: \(ColorToken.textPrimaryHex);
          background: \(ColorToken.bgBaseHex);
          margin: 16px;
        }
        img { max-width: 100%; height: auto; border-radius: 8px; }
        a { color: \(ColorToken.accentHex); }
        pre { overflow-x: auto; background: \(ColorToken.bgBaseHex); }
        """
    }
}

extension Color {
    init(dsHex: UInt32) {
        self.init(
            .sRGB,
            red: Double((dsHex >> 16) & 0xFF) / 255.0,
            green: Double((dsHex >> 8) & 0xFF) / 255.0,
            blue: Double(dsHex & 0xFF) / 255.0,
            opacity: 1.0
        )
    }
}
