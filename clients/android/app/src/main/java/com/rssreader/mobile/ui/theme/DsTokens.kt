package com.rssreader.mobile.ui.theme

import androidx.compose.ui.graphics.Color
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp

/**
 * Design tokens mirroring the team's --ds-* CSS variables (frontend-ui-spec.md)
 * so Android and Web share one visual language. Components must reference these
 * tokens instead of hardcoded colors, spacing, radii or font sizes.
 */
object DsColor {
    // Dark theme (default) — layered surfaces: bg -> surface-1 -> surface-2.
    val BgBase = Color(0xFF121418)
    val Surface1 = Color(0xFF1B1E24)
    val Surface2 = Color(0xFF252931)
    val SurfaceHover = Color(0xFF2B3038)
    val TextPrimary = Color(0xFFE6E8EC)
    val TextSecondary = Color(0xFFAEB4BE)
    val TextMuted = Color(0xFF8A919D)
    val Border = Color(0xFF2B3038)
    val BorderStrong = Color(0xFF363C46)
    val Accent = Color(0xFF3A9AFF)
    val AccentHover = Color(0xFF5BABFF)
    val AccentSoft = Color(0xFF142A41)
    val OnAccent = Color(0xFF06121E)

    // Light theme values are fixed by the spec and must not drift.
    val LightBgBase = Color(0xFFF6F7F9)
    val LightSurface = Color(0xFFFFFFFF)
    val LightSurfaceSubtle = Color(0xFFF9FAFB)
    val LightSurfaceHover = Color(0xFFF2F4F7)
    val LightTextPrimary = Color(0xFF171A1F)
    val LightTextSecondary = Color(0xFF5F6672)
    val LightTextMuted = Color(0xFF8A919D)
    val LightBorder = Color(0xFFE3E6EA)
    val LightBorderStrong = Color(0xFFD4D8DE)
    val LightAccent = Color(0xFF1688F8)
    val LightAccentHover = Color(0xFF0877E6)
    val LightAccentSoft = Color(0xFFEAF4FF)

    // Status colors are semantic only, never decorative.
    val Danger = Color(0xFFE5484D)
}

object DsSpace {
    val s1 = 4.dp
    val s2 = 8.dp
    val s3 = 12.dp
    val s4 = 16.dp
    val s6 = 24.dp
    val s8 = 32.dp
    val s10 = 40.dp
    val s12 = 48.dp

    /** Minimum touch target required by the spec. */
    val hitAreaMin = 44.dp
    val topbarControl = 40.dp
}

object DsRadius {
    val r1 = 4.dp
    val r2 = 8.dp
    val r3 = 12.dp
    val r4 = 16.dp
}

object DsSize {
    val icon16 = 16.dp
    val icon24 = 24.dp
    val icon32 = 32.dp
}

object DsFont {
    val caption = 12.sp
    val body = 14.sp
    val subtitle = 16.sp
    val title = 20.sp
    val display = 32.sp
}
