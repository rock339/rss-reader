package com.rssreader.mobile.ui

import android.graphics.BitmapFactory
import android.graphics.drawable.BitmapDrawable
import android.text.Html
import android.text.method.LinkMovementMethod
import android.widget.TextView
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material3.MaterialTheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.text.HtmlCompat
import com.rssreader.mobile.ui.theme.DsSpace
import kotlinx.coroutines.launch
import java.io.File

/**
 * Renders server-sanitized article HTML. Images point at /api/v1/assets/{id},
 * which needs the Bearer token, so they are read from the article image cache;
 * a cache miss triggers an authenticated fetch and re-renders.
 */
@Composable
fun ArticleBody(
    html: String,
    cachedImage: (String) -> File?,
    ensureImage: suspend (String) -> Unit,
    modifier: Modifier = Modifier
) {
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    var revision by remember(html) { mutableIntStateOf(0) }
    val textColor = MaterialTheme.colorScheme.onSurface.toArgb()
    val linkColor = MaterialTheme.colorScheme.primary.toArgb()

    AndroidView(
        modifier = modifier
            .fillMaxWidth()
            .background(MaterialTheme.colorScheme.background)
            .padding(horizontal = DsSpace.s4, vertical = DsSpace.s2),
        factory = { ctx ->
            TextView(ctx).apply {
                setTextColor(textColor)
                textSize = 16f
                setLineSpacing(0f, 1.5f)
                movementMethod = LinkMovementMethod.getInstance()
                setLinkTextColor(linkColor)
            }
        },
        update = { view ->
            @Suppress("UNUSED_EXPRESSION")
            revision
            val widthPx = view.width.takeIf { it > 0 } ?: context.resources.displayMetrics.widthPixels
            val paddingPx = with(density) { (DsSpace.s4 * 2).toPx() }.toInt()
            val availableWidth = (widthPx - paddingPx).coerceAtLeast(1)
            val getter = Html.ImageGetter { source ->
                if (source.isNullOrBlank()) return@ImageGetter null
                val file = cachedImage(source)
                if (file == null) {
                    scope.launch {
                        ensureImage(source)
                        revision += 1
                    }
                    return@ImageGetter null
                }
                val bitmap = BitmapFactory.decodeFile(file.absolutePath) ?: return@ImageGetter null
                if (bitmap.width <= 0 || bitmap.height <= 0) return@ImageGetter null
                val targetHeight = (availableWidth.toFloat() / bitmap.width * bitmap.height).toInt().coerceAtLeast(1)
                BitmapDrawable(context.resources, bitmap).apply {
                    setBounds(0, 0, availableWidth, targetHeight)
                }
            }
            view.text = HtmlCompat.fromHtml(html, HtmlCompat.FROM_HTML_MODE_LEGACY, getter, null)
        }
    )
}
