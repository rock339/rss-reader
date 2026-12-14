package com.rssreader.mobile.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material3.Button
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.RadioButton
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.style.TextOverflow
import com.rssreader.mobile.ui.theme.DsRadius
import com.rssreader.mobile.ui.theme.DsSpace

@Composable
fun SubscriptionScreen(
    state: UiState,
    onAdd: (String) -> Unit,
    onSelect: (String?) -> Unit
) {
    var url by rememberSaveable { mutableStateOf("") }

    Column(modifier = Modifier.fillMaxSize()) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = DsSpace.s4, vertical = DsSpace.s2),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(DsSpace.s2)
        ) {
            OutlinedTextField(
                value = url,
                onValueChange = { url = it },
                placeholder = { Text("https://example.com/feed.xml") },
                singleLine = true,
                shape = RoundedCornerShape(DsRadius.r2),
                modifier = Modifier
                    .weight(1f)
                    .testTag("subscription_url")
            )
            Button(
                onClick = {
                    if (url.isNotBlank()) {
                        onAdd(url)
                        url = ""
                    }
                },
                enabled = !state.syncing,
                shape = RoundedCornerShape(DsRadius.r2),
                modifier = Modifier
                    .height(DsSpace.hitAreaMin)
                    .testTag("subscription_add")
            ) {
                Icon(Icons.Filled.Add, contentDescription = null, modifier = Modifier.size(DsSpace.s6))
                Text("订阅")
            }
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clickable { onSelect(null) }
                .padding(horizontal = DsSpace.s4, vertical = DsSpace.s3),
            verticalAlignment = Alignment.CenterVertically
        ) {
            RadioButton(selected = state.subscriptionId == null, onClick = { onSelect(null) })
            Text(
                "全部订阅 · ${state.unreadCount} 未读",
                style = MaterialTheme.typography.bodyLarge
            )
        }

        LazyColumn(modifier = Modifier.fillMaxSize().testTag("subscription_list")) {
            items(state.subscriptions, key = { it.id }) { sub ->
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clickable { onSelect(sub.id) }
                        .padding(horizontal = DsSpace.s4, vertical = DsSpace.s3),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(DsSpace.s2)
                ) {
                    RadioButton(
                        selected = state.subscriptionId == sub.id,
                        onClick = { onSelect(sub.id) }
                    )
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = sub.title.ifBlank { sub.url },
                            style = MaterialTheme.typography.bodyLarge,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis
                        )
                        Text(
                            text = if (sub.websubStatus == "active") "实时 · ${sub.unreadCount} 未读" else "${sub.unreadCount} 未读",
                            style = MaterialTheme.typography.bodySmall,
                            color = MaterialTheme.colorScheme.onSurfaceVariant
                        )
                    }
                }
            }
        }
    }
}
