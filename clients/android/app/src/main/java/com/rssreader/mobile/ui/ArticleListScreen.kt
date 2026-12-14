package com.rssreader.mobile.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Search
import androidx.compose.material.icons.filled.Star
import androidx.compose.material.icons.filled.StarBorder
import androidx.compose.material3.FilterChip
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import com.rssreader.mobile.data.db.ArticleEntity
import com.rssreader.mobile.ui.theme.DsRadius
import com.rssreader.mobile.ui.theme.DsSpace
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter

private val timeFormatter: DateTimeFormatter =
    DateTimeFormatter.ofPattern("MM-dd HH:mm").withZone(ZoneId.systemDefault())

fun formatTimestamp(epochMillis: Long): String {
    if (epochMillis <= 0) return ""
    return runCatching { timeFormatter.format(Instant.ofEpochMilli(epochMillis)) }.getOrDefault("")
}

@Composable
fun ArticleListScreen(
    state: UiState,
    onQueryChange: (String) -> Unit,
    onFilterChange: (String) -> Unit,
    onOpen: (String) -> Unit,
    onToggleStar: (ArticleEntity) -> Unit
) {
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(MaterialTheme.colorScheme.background)
    ) {
        OutlinedTextField(
            value = state.query,
            onValueChange = onQueryChange,
            placeholder = { Text("搜索标题 / 正文") },
            leadingIcon = { Icon(Icons.Filled.Search, contentDescription = null) },
            singleLine = true,
            keyboardOptions = KeyboardOptions(imeAction = androidx.compose.ui.text.input.ImeAction.Search),
            shape = RoundedCornerShape(DsRadius.r2),
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = DsSpace.s4, vertical = DsSpace.s2)
                .testTag("article_search")
        )
        Row(
            horizontalArrangement = Arrangement.spacedBy(DsSpace.s2),
            modifier = Modifier.padding(horizontal = DsSpace.s4, vertical = DsSpace.s1)
        ) {
            listOf("all" to "全部", "unread" to "未读", "starred" to "收藏").forEach { (key, label) ->
                FilterChip(
                    selected = state.filter == key,
                    onClick = { onFilterChange(key) },
                    label = { Text(label) },
                    modifier = Modifier.testTag("filter_$key")
                )
            }
        }
        if (state.articles.isEmpty()) {
            Column(
                modifier = Modifier
                    .fillMaxSize()
                    .padding(DsSpace.s6),
                verticalArrangement = Arrangement.spacedBy(DsSpace.s2)
            ) {
                Text("没有文章", style = MaterialTheme.typography.titleMedium)
                Text(
                    if (state.offline) "当前离线，且本地没有缓存文章。" else "在「订阅」里粘贴一个 Feed URL 开始。",
                    style = MaterialTheme.typography.bodyMedium,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
            return
        }
        LazyColumn(modifier = Modifier.fillMaxSize().testTag("article_list")) {
            items(state.articles, key = { it.id }) { article ->
                ArticleRow(
                    article = article,
                    onClick = { onOpen(article.id) },
                    onToggleStar = { onToggleStar(article) }
                )
            }
        }
    }
}

@Composable
private fun ArticleRow(
    article: ArticleEntity,
    onClick: () -> Unit,
    onToggleStar: () -> Unit
) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clickable(onClick = onClick)
            .padding(horizontal = DsSpace.s4, vertical = DsSpace.s3),
        verticalAlignment = Alignment.CenterVertically
    ) {
        Column(
            modifier = Modifier.weight(1f),
            verticalArrangement = Arrangement.spacedBy(DsSpace.s1)
        ) {
            Text(
                text = article.title.ifBlank { "(无标题)" },
                style = MaterialTheme.typography.titleMedium,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                color = if (article.isRead) {
                    MaterialTheme.colorScheme.onSurfaceVariant
                } else {
                    MaterialTheme.colorScheme.onSurface
                }
            )
            Row(horizontalArrangement = Arrangement.spacedBy(DsSpace.s3)) {
                Text(
                    text = article.author.ifBlank { "未知作者" },
                    style = MaterialTheme.typography.bodySmall,
                    color = MaterialTheme.colorScheme.onSurfaceVariant,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false)
                )
                Text(
                    text = formatTimestamp(article.publishedAt),
                    style = MaterialTheme.typography.bodySmall,
                    fontFamily = FontFamily.Monospace,
                    color = MaterialTheme.colorScheme.onSurfaceVariant
                )
            }
        }
        IconButton(
            onClick = onToggleStar,
            modifier = Modifier
                .size(DsSpace.hitAreaMin)
                .testTag("star_${article.id}")
        ) {
            Icon(
                imageVector = if (article.isStarred) Icons.Filled.Star else Icons.Filled.StarBorder,
                contentDescription = if (article.isStarred) "取消收藏" else "收藏",
                tint = if (article.isStarred) {
                    MaterialTheme.colorScheme.primary
                } else {
                    MaterialTheme.colorScheme.onSurfaceVariant
                }
            )
        }
    }
}
