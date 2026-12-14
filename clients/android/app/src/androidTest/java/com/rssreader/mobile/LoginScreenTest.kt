package com.rssreader.mobile

import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextReplacement
import com.rssreader.mobile.ui.LoginScreen
import com.rssreader.mobile.ui.UiState
import com.rssreader.mobile.ui.theme.RssTheme
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test

class LoginScreenTest {

    @get:Rule
    val compose = createComposeRule()

    @Test
    fun loginSubmitsCredentials() {
        var captured: List<String>? = null
        compose.setContent {
            RssTheme {
                LoginScreen(
                    state = UiState(loggedIn = false, baseUrl = "http://10.0.2.2:8080"),
                    onLogin = { base, email, password, device ->
                        captured = listOf(base, email, password, device)
                    }
                )
            }
        }

        compose.onNodeWithTag("login_email").performTextReplacement("admin@example.com")
        compose.onNodeWithTag("login_password").performTextReplacement("admin12345")
        compose.onNodeWithTag("login_submit").performClick()
        compose.waitForIdle()

        assertEquals(
            listOf("http://10.0.2.2:8080", "admin@example.com", "admin12345", "android"),
            captured
        )
    }

    @Test
    fun loginShowsServerError() {
        compose.setContent {
            RssTheme {
                LoginScreen(
                    state = UiState(error = "invalid email or password"),
                    onLogin = { _, _, _, _ -> }
                )
            }
        }

        compose.onNodeWithTag("login_error").assertIsDisplayed()
        compose.onNodeWithText("invalid email or password").assertIsDisplayed()
    }

    @Test
    fun loginButtonIsDisabledWhileBusy() {
        compose.setContent {
            RssTheme {
                LoginScreen(state = UiState(loginBusy = true), onLogin = { _, _, _, _ -> })
            }
        }

        compose.onNodeWithTag("login_submit").assertIsNotEnabled()
        compose.onNodeWithText("登录中…").assertIsDisplayed()
    }
}
