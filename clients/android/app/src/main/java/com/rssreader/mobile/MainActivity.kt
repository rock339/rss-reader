package com.rssreader.mobile

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.activity.viewModels
import androidx.compose.runtime.getValue
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import com.rssreader.mobile.ui.AppViewModel
import com.rssreader.mobile.ui.RssApp
import com.rssreader.mobile.ui.theme.RssTheme

class MainActivity : ComponentActivity() {
    private val viewModel: AppViewModel by viewModels {
        AppViewModel.Factory(application as RssApplication)
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        setContent {
            RssTheme {
                val state by viewModel.state.collectAsStateWithLifecycle()
                RssApp(state = state, vm = viewModel)
            }
        }
    }

    override fun onStart() {
        super.onStart()
        // Foreground sync: pull changes and flush the outbox whenever the app
        // becomes visible. Background sync is intentionally left to WorkManager.
        viewModel.refresh()
    }
}
