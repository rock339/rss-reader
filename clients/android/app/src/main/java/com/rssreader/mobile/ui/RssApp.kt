package com.rssreader.mobile.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.Logout
import androidx.compose.material.icons.filled.Article
import androidx.compose.material.icons.filled.Refresh
import androidx.compose.material.icons.filled.RssFeed
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.NavigationBar
import androidx.compose.material3.NavigationBarItem
import androidx.compose.material3.Scaffold
import androidx.compose.material3.Surface
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.TopAppBar
import androidx.compose.material3.TopAppBarDefaults
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import com.rssreader.mobile.ui.theme.DsSpace

@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun RssApp(state: UiState, vm: AppViewModel) {
    if (!state.loggedIn) {
        LoginScreen(state = state, onLogin = vm::login)
        return
    }

    val selected = state.selected
    if (selected != null) {
        Column {
            ArticleDetailScreen(
                state = state,
                detail = selected,
                onBack = vm::closeArticle,
                onToggleStar = { vm.toggleStar(selected.article) },
                onToggleRead = { vm.toggleRead(selected.article) },
                onFulltext = vm::requestFulltext,
                cachedImage = vm::cachedImage,
                ensureImage = vm::ensureImage
            )
            ErrorBar(state = state, onDismiss = vm::dismissError)
        }
        return
    }

    var tab by rememberSaveable { mutableIntStateOf(0) }
    Scaffold(
        topBar = {
            TopAppBar(
                title = { Text("RSS") },
                colors = TopAppBarDefaults.topAppBarColors(
                    containerColor = MaterialTheme.colorScheme.surface,
                    titleContentColor = MaterialTheme.colorScheme.onSurface
                ),
                actions = {
                    if (state.offline) {
                        Text(
                            "离线",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant,
                            modifier = Modifier.padding(end = DsSpace.s1)
                        )
                    }
                    if (state.pendingCount > 0) {
                        Text(
                            "${state.pendingCount} 待同步",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.primary,
                            modifier = Modifier.padding(end = DsSpace.s1)
                        )
                    }
                    IconButton(
                        onClick = { vm.refresh() },
                        enabled = !state.syncing,
                        modifier = Modifier.testTag("topbar_refresh")
                    ) {
                        Icon(Icons.Filled.Refresh, contentDescription = "同步")
                    }
                    IconButton(onClick = vm::logout, modifier = Modifier.testTag("topbar_logout")) {
                        Icon(Icons.AutoMirrored.Filled.Logout, contentDescription = "退出登录")
                    }
                }
            )
        },
        bottomBar = {
            NavigationBar(containerColor = MaterialTheme.colorScheme.surface) {
                NavigationBarItem(
                    selected = tab == 0,
                    onClick = { tab = 0 },
                    icon = { Icon(Icons.Filled.Article, contentDescription = null) },
                    label = { Text("文章") },
                    modifier = Modifier.testTag("tab_articles")
                )
                NavigationBarItem(
                    selected = tab == 1,
                    onClick = { tab = 1 },
                    icon = { Icon(Icons.Filled.RssFeed, contentDescription = null) },
                    label = { Text("订阅") },
                    modifier = Modifier.testTag("tab_subscriptions")
                )
            }
        }
    ) { innerPadding ->
        Column(
            modifier = Modifier
                .padding(innerPadding)
                .fillMaxWidth()
        ) {
            ErrorBar(state = state, onDismiss = vm::dismissError)
            when (tab) {
                0 -> ArticleListScreen(
                    state = state,
                    onQueryChange = vm::setQuery,
                    onFilterChange = vm::setFilter,
                    onOpen = vm::openArticle,
                    onToggleStar = vm::toggleStar
                )
                else -> SubscriptionScreen(
                    state = state,
                    onAdd = vm::addSubscription,
                    onSelect = { id ->
                        vm.selectSubscription(id)
                        tab = 0
                    }
                )
            }
        }
    }
}

@Composable
private fun ErrorBar(state: UiState, onDismiss: () -> Unit) {
    val message = state.error ?: state.notice ?: return
    Surface(color = MaterialTheme.colorScheme.surfaceVariant) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = DsSpace.s4, vertical = DsSpace.s1),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween
        ) {
            Text(
                text = message,
                style = MaterialTheme.typography.bodySmall,
                color = MaterialTheme.colorScheme.onSurfaceVariant,
                modifier = Modifier.weight(1f)
            )
            TextButton(onClick = onDismiss) { Text("知道了") }
        }
    }
}
