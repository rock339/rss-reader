package com.rssreader.mobile.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.OpenInNew
import androidx.compose.material.icons.filled.Star
import androidx.compose.material.icons.filled.StarBorder
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedButton
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalUriHandler
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import com.rssreader.mobile.ui.theme.DsSpace
import java.io.File

@Composable
fun ArticleDetailScreen(
    state: UiState,
    detail: ArticleDetailUi,
    onBack: () -> Unit,
    onToggleStar: () -> Unit,
    onToggleRead: () -> Unit,
    onFulltext: () -> Unit,
    cachedImage: (String) -> File?,
    ensureImage: suspend (String) -> Unit
) {
    val uriHandler = LocalUriHandler.current
    Column(
        modifier = Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .testTag("article_detail")
    ) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = DsSpace.s2, vertical = DsSpace.s1),
            verticalAlignment = Alignment.CenterVertically
        ) {
            IconButton(onClick = onBack, modifier = Modifier.height(DsSpace.hitAreaMin)) {
                Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = "返回列表")
            }
            Text(
                "返回列表",
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            Row(modifier = Modifier.weight(1f), horizontalArrangement = Arrangement.End) {
                if (state.pendingCount > 0) {
                    Text(
                        "${state.pendingCount} 待同步",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.primary,
                        modifier = Modifier.padding(end = DsSpace.s2)
                    )
                }
                if (state.offline) {
                    Text(
                        "离线",
                        style = MaterialTheme.typography.bodySmall,
                        color = MaterialTheme.colorScheme.onSurfaceVariant
                    )
                }
            }
        }

        Text(
            text = detail.article.title.ifBlank { "(无标题)" },
            style = MaterialTheme.typography.titleLarge,
            modifier = Modifier.padding(horizontal = DsSpace.s4)
        )
        Row(
            modifier = Modifier.padding(horizontal = DsSpace.s4, vertical = DsSpace.s2),
            horizontalArrangement = Arrangement.spacedBy(DsSpace.s3),
            verticalAlignment = Alignment.CenterVertically
        ) {
            Text(
                detail.article.author.ifBlank { "未知作者" },
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            Text(
                formatTimestamp(detail.article.publishedAt),
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant
            )
            if (detail.article.url.isNotBlank()) {
                TextButton(onClick = { uriHandler.openUri(detail.article.url) }) {
                    Icon(Icons.Filled.OpenInNew, contentDescription = null)
                    Text("原文", style = MaterialTheme.typography.bodySmall)
                }
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = DsSpace.s4, vertical = DsSpace.s2),
            horizontalArrangement = Arrangement.spacedBy(DsSpace.s2)
        ) {
            OutlinedButton(
                onClick = onToggleStar,
                shape = RoundedCornerShape(com.rssreader.mobile.ui.theme.DsRadius.r2),
                modifier = Modifier.height(DsSpace.hitAreaMin)
            ) {
                Icon(
                    if (detail.article.isStarred) Icons.Filled.Star else Icons.Filled.StarBorder,
                    contentDescription = null
                )
                Text(if (detail.article.isStarred) "取消收藏" else "收藏")
            }
            OutlinedButton(
                onClick = onToggleRead,
                shape = RoundedCornerShape(com.rssreader.mobile.ui.theme.DsRadius.r2),
                modifier = Modifier.height(DsSpace.hitAreaMin)
            ) {
                Text(if (detail.article.isRead) "标记未读" else "标记已读")
            }
            if (detail.fulltextStatus != "available") {
                OutlinedButton(
                    onClick = onFulltext,
                    enabled = !state.fulltextBusy,
                    shape = RoundedCornerShape(com.rssreader.mobile.ui.theme.DsRadius.r2),
                    modifier = Modifier.height(DsSpace.hitAreaMin)
                ) {
                    Text(if (state.fulltextBusy) "抓取中…" else "抓取全文")
                }
            } else {
                Text(
                    "已使用全文",
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    modifier = Modifier.align(Alignment.CenterVertically)
                )
            }
        }

        if (state.selectedLoading && detail.html.isBlank()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(DsSpace.s6),
                horizontalArrangement = Arrangement.Center
            ) {
                CircularProgressIndicator()
            }
        }

        val html = detail.html.ifBlank {
            detail.article.summary.takeIf { it.isNotBlank() }?.let { "<p>$it</p>" }.orEmpty()
        }
        if (html.isNotBlank()) {
            ArticleBody(html = html, cachedImage = cachedImage, ensureImage = ensureImage)
        } else {
            Text(
                "正文尚未缓存，联网后打开一次即可离线阅读。",
                style = MaterialTheme.typography.bodyMedium,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(DsSpace.s4)
            )
        }

        if (detail.cached) {
            Text(
                "正文已缓存，可离线阅读",
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.padding(horizontal = DsSpace.s4, vertical = DsSpace.s4)
            )
        }
        Column(modifier = Modifier.padding(bottom = DsSpace.s12)) {}
    }
}
