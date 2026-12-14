package com.rssreader.mobile.ui.theme

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Typography
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight

private val DarkScheme = darkColorScheme(
    primary = DsColor.Accent,
    onPrimary = DsColor.OnAccent,
    primaryContainer = DsColor.AccentSoft,
    onPrimaryContainer = DsColor.Accent,
    secondary = DsColor.TextSecondary,
    onSecondary = DsColor.BgBase,
    background = DsColor.BgBase,
    onBackground = DsColor.TextPrimary,
    surface = DsColor.Surface1,
    onSurface = DsColor.TextPrimary,
    surfaceVariant = DsColor.Surface2,
    onSurfaceVariant = DsColor.TextSecondary,
    outline = DsColor.Border,
    outlineVariant = DsColor.BorderStrong,
    error = DsColor.Danger
)

private val LightScheme = lightColorScheme(
    primary = DsColor.LightAccent,
    onPrimary = DsColor.LightSurface,
    primaryContainer = DsColor.LightAccentSoft,
    onPrimaryContainer = DsColor.LightAccent,
    secondary = DsColor.LightTextSecondary,
    onSecondary = DsColor.LightSurface,
    background = DsColor.LightBgBase,
    onBackground = DsColor.LightTextPrimary,
    surface = DsColor.LightSurface,
    onSurface = DsColor.LightTextPrimary,
    surfaceVariant = DsColor.LightSurfaceSubtle,
    onSurfaceVariant = DsColor.LightTextSecondary,
    outline = DsColor.LightBorder,
    outlineVariant = DsColor.LightBorderStrong,
    error = DsColor.Danger
)

private val RssTypography = Typography(
    displaySmall = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.display, fontWeight = FontWeight.SemiBold),
    titleLarge = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.title, fontWeight = FontWeight.SemiBold),
    titleMedium = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.subtitle, fontWeight = FontWeight.Medium),
    bodyLarge = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.subtitle, fontWeight = FontWeight.Normal),
    bodyMedium = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.body, fontWeight = FontWeight.Normal),
    bodySmall = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.caption, fontWeight = FontWeight.Normal),
    labelLarge = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.body, fontWeight = FontWeight.Medium),
    labelSmall = TextStyle(fontFamily = FontFamily.SansSerif, fontSize = DsFont.caption, fontWeight = FontWeight.Normal)
)

@Composable
fun RssTheme(
    darkTheme: Boolean = isSystemInDarkTheme(),
    content: @Composable () -> Unit
) {
    MaterialTheme(
        colorScheme = if (darkTheme) DarkScheme else LightScheme,
        typography = RssTypography,
        content = content
    )
}
