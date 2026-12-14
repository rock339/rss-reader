package com.rssreader.mobile

import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import com.rssreader.mobile.data.db.ArticleEntity
import com.rssreader.mobile.ui.ArticleListScreen
import com.rssreader.mobile.ui.UiState
import com.rssreader.mobile.ui.theme.RssTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test

class ArticleListScreenTest {

    @get:Rule
    val compose = createComposeRule()

    private fun article(id: String, title: String, isRead: Boolean, isStarred: Boolean) = ArticleEntity(
        id = id,
        subscriptionId = "sub-1",
        folderId = null,
        title = title,
        author = "作者",
        url = "https://example.com/$id",
        publishedAt = 1_766_512_800_000,
        fetchedAt = 1_766_512_900_000,
        summary = "摘要",
        isRead = isRead,
        isStarred = isStarred,
        stateVersion = 1,
        contentVersion = 1,
        hasAssets = false
    )

    @Test
    fun cachedArticlesAreListed() {
        compose.setContent {
            RssTheme {
                ArticleListScreen(
                    state = UiState(
                        loggedIn = true,
                        articles = listOf(
                            article("a1", "第一篇", isRead = false, isStarred = false),
                            article("a2", "第二篇", isRead = true, isStarred = true)
                        )
                    ),
                    onQueryChange = {},
                    onFilterChange = {},
                    onOpen = {},
                    onToggleStar = {}
                )
            }
        }

        compose.onNodeWithText("第一篇").assertIsDisplayed()
        compose.onNodeWithText("第二篇").assertIsDisplayed()
    }

    @Test
    fun tappingAnArticleOpensIt() {
        var opened: String? = null
        compose.setContent {
            RssTheme {
                ArticleListScreen(
                    state = UiState(
                        loggedIn = true,
                        articles = listOf(article("a1", "点我", isRead = false, isStarred = false))
                    ),
                    onQueryChange = {},
                    onFilterChange = {},
                    onOpen = { opened = it },
                    onToggleStar = {}
                )
            }
        }

        compose.onNodeWithText("点我").performClick()
        compose.waitForIdle()
        assertEquals("a1", opened)
    }

    @Test
    fun starButtonTogglesTheSelection() {
        var starred: ArticleEntity? = null
        compose.setContent {
            RssTheme {
                ArticleListScreen(
                    state = UiState(
                        loggedIn = true,
                        articles = listOf(article("a1", "收藏测试", isRead = false, isStarred = false))
                    ),
                    onQueryChange = {},
                    onFilterChange = {},
                    onOpen = {},
                    onToggleStar = { starred = it }
                )
            }
        }

        compose.onNodeWithTag("star_a1").performClick()
        compose.waitForIdle()
        assertEquals("a1", starred?.id)
    }

    @Test
    fun emptyStateExplainsOfflineCache() {
        compose.setContent {
            RssTheme {
                ArticleListScreen(
                    state = UiState(loggedIn = true, offline = true, articles = emptyList()),
                    onQueryChange = {},
                    onFilterChange = {},
                    onOpen = {},
                    onToggleStar = {}
                )
            }
        }

        compose.onNodeWithText("当前离线，且本地没有缓存文章。").assertIsDisplayed()
    }
}
