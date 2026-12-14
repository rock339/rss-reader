package com.rssreader.mobile.ui

import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewModelScope
import com.rssreader.mobile.RssApplication
import com.rssreader.mobile.data.ApiException
import com.rssreader.mobile.data.AuthPolicy
import com.rssreader.mobile.data.SessionStore
import com.rssreader.mobile.data.db.ArticleEntity
import com.rssreader.mobile.data.db.FolderEntity
import com.rssreader.mobile.data.db.SubscriptionEntity
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.launch

data class ArticleDetailUi(
    val article: ArticleEntity,
    val html: String,
    val fulltextStatus: String,
    val cached: Boolean
)

data class UiState(
    val loggedIn: Boolean = false,
    val email: String = "",
    val baseUrl: String = SessionStore.DEFAULT_BASE_URL,
    val articles: List<ArticleEntity> = emptyList(),
    val subscriptions: List<SubscriptionEntity> = emptyList(),
    val folders: List<FolderEntity> = emptyList(),
    val selected: ArticleDetailUi? = null,
    val selectedLoading: Boolean = false,
    val filter: String = "all",
    val query: String = "",
    val subscriptionId: String? = null,
    val offline: Boolean = false,
    val syncing: Boolean = false,
    val pendingCount: Int = 0,
    val unreadCount: Int = 0,
    val loginBusy: Boolean = false,
    val fulltextBusy: Boolean = false,
    val error: String? = null,
    val notice: String? = null
)

class AppViewModel(private val app: RssApplication) : ViewModel() {
    private val repo = app.repository
    private val api = app.api
    private val session = app.sessionStore

    private val _state = MutableStateFlow(
        UiState(loggedIn = session.isLoggedIn, email = session.email, baseUrl = session.baseUrl)
    )
    val state: StateFlow<UiState> = _state.asStateFlow()

    private var searchJob: Job? = null

    init {
        if (session.isLoggedIn) {
            api.updateSession(session.baseUrl, session.token)
            viewModelScope.launch { refresh() }
        }
    }

    fun login(baseUrl: String, email: String, password: String, deviceName: String) {
        viewModelScope.launch {
            _state.update { it.copy(loginBusy = true, error = null) }
            val normalized = normalizeBaseUrl(baseUrl)
            val device = deviceName.ifBlank { "android" }
            try {
                api.updateSession(normalized, null)
                val issued = api.createDeviceToken(email.trim(), password, device)
                session.save(normalized, email.trim(), issued.token, issued.tokenId, device)
                api.updateSession(normalized, issued.token)
                repo.bootstrap()
                repo.pullChanges()
                _state.update {
                    it.copy(loggedIn = true, email = email.trim(), baseUrl = normalized, offline = false)
                }
                reloadLocal()
                viewModelScope.launch { runCatching { repo.prefetchBodies() } }
            } catch (e: Exception) {
                _state.update { it.copy(error = humanError(e)) }
            } finally {
                _state.update { it.copy(loginBusy = false) }
            }
        }
    }

    fun logout() {
        session.clearToken()
        api.updateSession(session.baseUrl, null)
        // Local cache is intentionally kept: signing out must not destroy the
        // offline library (same rule as the Web client on 401).
        _state.update { it.copy(loggedIn = false, selected = null, pendingCount = 0) }
    }

    fun refresh(waitSeconds: Int = 0) {
        if (!_state.value.loggedIn) return
        viewModelScope.launch {
            _state.update { it.copy(syncing = true, error = null) }
            try {
                repo.sync(waitSeconds)
                _state.update { it.copy(offline = false) }
                reloadLocal()
            } catch (e: ApiException) {
                if (AuthPolicy.shouldClearCredentials(e.status, e.code)) {
                    session.clearToken()
                    api.updateSession(api.baseUrl, null)
                    _state.update { it.copy(loggedIn = false, error = AuthPolicy.message(e.status, e.code, e.message)) }
                } else {
                    _state.update { it.copy(offline = true, error = humanError(e)) }
                }
            } catch (e: Exception) {
                _state.update { it.copy(offline = true, error = humanError(e)) }
            } finally {
                _state.update { it.copy(syncing = false) }
            }
        }
    }

    fun setFilter(filter: String) {
        _state.update { it.copy(filter = filter) }
        viewModelScope.launch { reloadArticles() }
    }

    fun selectSubscription(id: String?) {
        _state.update { it.copy(subscriptionId = id, selected = null) }
        viewModelScope.launch { reloadArticles() }
    }

    fun setQuery(query: String) {
        _state.update { it.copy(query = query) }
        searchJob?.cancel()
        searchJob = viewModelScope.launch {
            delay(300)
            val trimmed = query.trim()
            if (trimmed.length >= 3) {
                runCatching { repo.searchRemote(trimmed) }
                    .onSuccess { results -> _state.update { it.copy(articles = results, offline = false) } }
                    .onFailure { _state.update { s -> s.copy(offline = true) } }
            } else {
                reloadArticles()
            }
        }
    }

    fun openArticle(id: String) {
        if (_state.value.selected?.article?.id == id && !_state.value.selectedLoading) return
        val local = _state.value.articles.firstOrNull { it.id == id }
        viewModelScope.launch {
            _state.update {
                it.copy(
                    selected = local?.let { a -> ArticleDetailUi(a, "", "", cached = true) },
                    selectedLoading = true
                )
            }
            try {
                val detail = repo.detail(id)
                val article = detail.article
                if (article == null) {
                    _state.update { it.copy(error = "文章不存在", selectedLoading = false) }
                    return@launch
                }
                _state.update {
                    it.copy(
                        selected = ArticleDetailUi(
                            article = article,
                            html = detail.body?.html.orEmpty(),
                            fulltextStatus = detail.body?.fulltextStatus.orEmpty(),
                            cached = detail.body != null
                        ),
                        offline = false
                    )
                }
                if (!article.isRead) {
                    repo.enqueueState(id, true, null)
                    runCatching { repo.flushOutbox() }
                    reloadLocal()
                }
            } catch (e: Exception) {
                if (_state.value.selected != null) {
                    _state.update { it.copy(offline = true, error = "离线模式：显示本地缓存") }
                } else {
                    _state.update { it.copy(error = humanError(e)) }
                }
            } finally {
                _state.update { it.copy(selectedLoading = false) }
            }
        }
    }

    fun closeArticle() {
        _state.update { it.copy(selected = null) }
    }

    fun toggleStar(article: ArticleEntity) {
        viewModelScope.launch {
            val target = !article.isStarred
            val pending = repo.enqueueState(article.id, null, target)
            _state.update { s ->
                s.copy(
                    pendingCount = pending,
                    articles = s.articles.map { if (it.id == article.id) it.copy(isStarred = target) else it },
                    selected = s.selected?.let { sel ->
                        if (sel.article.id == article.id) sel.copy(article = sel.article.copy(isStarred = target)) else sel
                    }
                )
            }
            val result = runCatching { repo.flushOutbox() }
            _state.update { it.copy(offline = result.isFailure) }
            reloadLocal()
        }
    }

    fun toggleRead(article: ArticleEntity) {
        viewModelScope.launch {
            val target = !article.isRead
            val pending = repo.enqueueState(article.id, target, null)
            _state.update { s ->
                s.copy(
                    pendingCount = pending,
                    articles = s.articles.map { if (it.id == article.id) it.copy(isRead = target) else it },
                    selected = s.selected?.let { sel ->
                        if (sel.article.id == article.id) sel.copy(article = sel.article.copy(isRead = target)) else sel
                    }
                )
            }
            runCatching { repo.flushOutbox() }
            reloadLocal()
        }
    }

    fun addSubscription(url: String) {
        if (url.isBlank()) return
        viewModelScope.launch {
            _state.update { it.copy(syncing = true, error = null) }
            try {
                repo.addSubscription(url.trim())
                _state.update { it.copy(notice = "订阅已添加，正在抓取") }
                reloadLocal()
                delay(1200)
                refresh()
            } catch (e: Exception) {
                _state.update { it.copy(error = humanError(e)) }
            } finally {
                _state.update { it.copy(syncing = false) }
            }
        }
    }

    fun requestFulltext() {
        val selected = _state.value.selected ?: return
        if (_state.value.fulltextBusy) return
        viewModelScope.launch {
            _state.update { it.copy(fulltextBusy = true, error = null) }
            try {
                val job = repo.requestFulltext(selected.article.id)
                val finished = repo.awaitJob(job.id)
                if (finished.status != "done") throw ApiException(0, "fulltext_failed", "全文抓取失败，已保留原文")
                val detail = repo.detail(selected.article.id)
                _state.update {
                    it.copy(
                        selected = ArticleDetailUi(
                            article = detail.article ?: selected.article,
                            html = detail.body?.html.orEmpty(),
                            fulltextStatus = detail.body?.fulltextStatus.orEmpty(),
                            cached = true
                        )
                    )
                }
                reloadLocal()
            } catch (e: Exception) {
                _state.update { it.copy(error = humanError(e)) }
            } finally {
                _state.update { it.copy(fulltextBusy = false) }
            }
        }
    }

    fun cachedImage(pathOrUrl: String): java.io.File? = app.imageCache.cachedFile(pathOrUrl)

    suspend fun ensureImage(pathOrUrl: String) {
        runCatching { app.imageCache.ensureCached(pathOrUrl) }
    }

    fun dismissError() {
        _state.update { it.copy(error = null, notice = null) }
    }

    private suspend fun reloadArticles() {
        val s = _state.value
        val articles = runCatching {
            repo.localArticles(s.subscriptionId, null, s.filter, s.query)
        }.getOrDefault(emptyList())
        _state.update { it.copy(articles = articles) }
    }

    private suspend fun reloadLocal() {
        val s = _state.value
        val articles = runCatching {
            repo.localArticles(s.subscriptionId, null, s.filter, s.query)
        }.getOrDefault(emptyList())
        _state.update {
            it.copy(
                articles = articles,
                subscriptions = runCatching { repo.subscriptions() }.getOrDefault(it.subscriptions),
                folders = runCatching { repo.folders() }.getOrDefault(it.folders),
                pendingCount = runCatching { repo.pendingCount() }.getOrDefault(it.pendingCount),
                unreadCount = runCatching { repo.unreadCount() }.getOrDefault(it.unreadCount)
            )
        }
    }

    private fun humanError(e: Exception): String = when (e) {
        is ApiException -> e.message
        else -> e.message ?: e.javaClass.simpleName
    }

    private fun normalizeBaseUrl(raw: String): String {
        val trimmed = raw.trim().trimEnd('/')
        return if (trimmed.startsWith("http://") || trimmed.startsWith("https://")) trimmed else "http://$trimmed"
    }

    class Factory(private val app: RssApplication) : ViewModelProvider.Factory {
        @Suppress("UNCHECKED_CAST")
        override fun <T : ViewModel> create(modelClass: Class<T>): T = AppViewModel(app) as T
    }
}
