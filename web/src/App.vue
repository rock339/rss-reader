<script setup>
import { computed, onMounted, ref } from 'vue'
import {
  enqueue,
  loadOutbox,
  pendingCount,
  replay,
  saveOutbox
} from './outbox.js'
import SetupView from './views/SetupView.vue'
import RegisterView from './views/RegisterView.vue'
import ForgotPasswordView from './views/ForgotPasswordView.vue'
import ResetPasswordView from './views/ResetPasswordView.vue'
import AccountView from './views/AccountView.vue'
import AdminView from './views/AdminView.vue'

const user = ref(null)
const email = ref('')
const password = ref('')
const error = ref('')
const offline = ref(false)
const loading = ref(false)
const folders = ref([])
const subs = ref([])
const articles = ref([])
const selectedSub = ref('')
const stateFilter = ref('all')
const query = ref('')
const selected = ref(null)
const addURL = ref('')
const busy = ref(false)
const fulltextBusy = ref(false)
let searchTimer = null
const outboxQueue = ref([])
const flushing = ref(false)
const theme = ref('dark')
const mobileNav = ref(false)
const needsSetup = ref(false)
const siteName = ref('RSS Reader')
const allowRegistration = ref(false)
const view = ref('articles')
const authMode = ref('login')
const resetToken = ref('')
const cacheKey = 'rss-reader-articles-v1'
const userKey = 'rss-reader-user-v1'
const detailKey = 'rss-reader-details-v1'
const themeKey = 'rss-reader-theme-v1'
const details = ref({})

const filtered = computed(() => {
  let out = articles.value
  if (stateFilter.value === 'unread') out = out.filter(a => !a.is_read)
  if (stateFilter.value === 'starred') out = out.filter(a => a.is_starred)
  const q = query.value.trim().toLowerCase()
  // Server FTS handles queries >= 3 chars (including body); short queries stay local.
  if (q && q.length < 3) out = out.filter(a => (a.title + ' ' + a.author).toLowerCase().includes(q))
  return out
})
const unreadCount = computed(() => articles.value.filter(a => !a.is_read).length)
const pending = computed(() => pendingCount(outboxQueue.value))

function applyTheme() {
  document.documentElement.dataset.theme = theme.value
  try { localStorage.setItem(themeKey, theme.value) } catch { /* quota/privacy */ }
}
function toggleTheme() {
  theme.value = theme.value === 'dark' ? 'light' : 'dark'
  applyTheme()
}

async function api(path, options = {}) {
  const res = await fetch('/api/v1' + path, {
    credentials: 'same-origin',
    ...options,
    headers: { 'Content-Type': 'application/json', ...(options.headers || {}) }
  })
  if (res.status === 401) {
    user.value = null
    try { localStorage.removeItem(userKey) } catch { /* privacy */ }
    const err = new Error('请重新登录')
    err.status = 401
    throw err
  }
  if (!res.ok) {
    let detail = res.statusText
    let code = ''
    try {
      const p = await res.json()
      detail = p.detail || p.title || detail
      code = p.code || ''
    } catch { /* ignore */ }
    const err = new Error(detail)
    err.status = res.status
    err.code = code
    throw err
  }
  if (res.status === 204) return null
  return res.json()
}

function applyServerState(id, st) {
  for (const a of articles.value) {
    if (a.id !== id) continue
    a.is_read = st.is_read
    a.is_starred = st.is_starred
    a.state_version = st.version
    a.pending_read = false
    a.pending_starred = false
  }
  if (selected.value && selected.value.id === id) {
    selected.value.is_read = st.is_read
    selected.value.is_starred = st.is_starred
    selected.value.state_version = st.version
  }
}

function mergeServerArticles(items) {
  const previous = new Map(articles.value.map(a => [a.id, a]))
  const merged = (items || []).map(a => {
    const old = previous.get(a.id)
    if (old && (old.pending_read || old.pending_starred)) {
      return {
        ...a,
        is_read: old.is_read,
        is_starred: old.is_starred,
        pending_read: old.pending_read,
        pending_starred: old.pending_starred
      }
    }
    return a
  })
  for (const [id, old] of previous) {
    if ((old.pending_read || old.pending_starred) && !merged.some(a => a.id === id)) {
      merged.unshift(old)
    }
  }
  return merged
}

async function login() {
  error.value = ''
  busy.value = true
  try {
    const data = await api('/auth/login', {
      method: 'POST',
      body: JSON.stringify({ email: email.value, password: password.value })
    })
    user.value = data.user
    authMode.value = 'login'
    view.value = 'articles'
    try { localStorage.setItem(userKey, JSON.stringify(data.user)) } catch { /* quota/privacy */ }
    await loadAll()
    await flushOutbox()
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

function clearResetToken() {
  resetToken.value = ''
  try {
    const url = new URL(window.location.href)
    url.searchParams.delete('token')
    window.history.replaceState({}, '', url.pathname + url.search + url.hash)
  } catch { /* history unavailable */ }
}

async function loadMeta() {
  try {
    const meta = await api('/meta')
    needsSetup.value = !!meta.needs_setup
    siteName.value = meta.site_name || 'RSS Reader'
    allowRegistration.value = !!(meta.registration || (meta.features && meta.features.registration))
  } catch {
    // Older server or offline: assume the instance is already initialised and
    // fall back to the login screen.
  }
}

function onAuthenticated(u) {
  user.value = u
  needsSetup.value = false
  authMode.value = 'login'
  view.value = 'articles'
  try { localStorage.setItem(userKey, JSON.stringify(u)) } catch { /* quota/privacy */ }
  loadAll().then(flushOutbox).catch(() => { /* offline cache stays */ })
}

async function logout() {
  try {
    await api('/auth/logout', { method: 'POST' })
  } catch {
    // Session may already be revoked; local state is cleared regardless.
  }
  user.value = null
  view.value = 'articles'
  try { localStorage.removeItem(userKey) } catch { /* privacy */ }
}

async function loadAll() {
  loading.value = true
  try {
    const [f, s] = await Promise.all([api('/folders'), api('/subscriptions')])
    folders.value = f.items || []
    subs.value = s.items || []
    await loadArticles()
    offline.value = false
  } catch (e) {
    offline.value = true
    if (!articles.value.length) error.value = e.message
  } finally {
    loading.value = false
  }
}

async function loadArticles() {
  const params = new URLSearchParams({ limit: '100', state: stateFilter.value })
  if (selectedSub.value) params.set('subscription_id', selectedSub.value)
  if (query.value.trim().length >= 3) params.set('q', query.value.trim())
  const data = await api('/articles?' + params.toString())
  articles.value = mergeServerArticles(data.items)
  try { localStorage.setItem(cacheKey, JSON.stringify(articles.value)) } catch { /* quota/privacy */ }
}

function useCache() {
  try {
    const raw = localStorage.getItem(cacheKey)
    if (raw) articles.value = JSON.parse(raw)
    const d = localStorage.getItem(detailKey)
    if (d) details.value = JSON.parse(d)
  } catch { /* ignore */ }
}

async function selectSub(id) {
  selectedSub.value = id
  selected.value = null
  mobileNav.value = false
  try {
    await loadArticles()
  } catch (e) {
    offline.value = true
    error.value = e.message
  }
}

async function setFilter(next) {
  stateFilter.value = next
  try { await loadArticles() } catch (e) { error.value = e.message }
}

function onSearchInput() {
  clearTimeout(searchTimer)
  searchTimer = setTimeout(() => { loadArticles().catch(e => { error.value = e.message }) }, 300)
}

async function openArticle(a) {
  mobileNav.value = false
  try {
    selected.value = await api('/articles/' + a.id)
    details.value[a.id] = selected.value
    try { localStorage.setItem(detailKey, JSON.stringify(details.value)) } catch { /* quota/privacy */ }
    if (!a.is_read) {
      await patchState(a, { is_read: true })
    }
  } catch (e) {
    if (details.value[a.id]) {
      selected.value = details.value[a.id]
      offline.value = true
    } else {
      error.value = e.message
    }
  }
}

async function patchState(a, patch) {
  if ('is_read' in patch) {
    a.is_read = patch.is_read
    a.pending_read = true
  }
  if ('is_starred' in patch) {
    a.is_starred = patch.is_starred
    a.pending_starred = true
  }
  if (selected.value && selected.value.id === a.id) {
    if ('is_read' in patch) selected.value.is_read = patch.is_read
    if ('is_starred' in patch) selected.value.is_starred = patch.is_starred
  }
  const result = enqueue(outboxQueue.value, { article_id: a.id, patch })
  outboxQueue.value = result.queue
  saveOutbox(outboxQueue.value)
  await flushOutbox()
}

async function flushOutbox() {
  if (flushing.value || !outboxQueue.value.length || !user.value) return
  if (typeof navigator !== 'undefined' && navigator.onLine === false) {
    offline.value = true
    return
  }
  flushing.value = true
  let changed = false
  try {
    const result = await replay(outboxQueue.value, op => api('/articles/' + op.article_id + '/state', {
      method: 'PATCH',
      headers: { 'Idempotency-Key': op.id },
      body: JSON.stringify({ mutation_id: op.id, ...op.patch })
    }), {
      maxOps: 100,
      onAck: (op, st) => {
        applyServerState(op.article_id, st)
        offline.value = false
      },
      onDrop: () => { changed = true },
      onRetry: (op, e) => {
        if (!e.status) offline.value = true
        error.value = e.message
      }
    })
    outboxQueue.value = result.queue
    saveOutbox(outboxQueue.value)
    if (result.acked.length || result.dropped.length) changed = true
  } finally {
    flushing.value = false
  }
  if (changed && !outboxQueue.value.length) {
    try { await loadArticles() } catch { /* keep local */ }
  }
}

async function toggleStar(a, event) {
  event.stopPropagation()
  await patchState(a, { is_starred: !a.is_starred })
}

async function requestFulltext() {
  if (!selected.value || fulltextBusy.value) return
  fulltextBusy.value = true
  error.value = ''
  const id = selected.value.id
  try {
    const job = await api('/articles/' + id + '/fulltext', { method: 'POST' })
    for (let i = 0; i < 20; i++) {
      await new Promise(r => setTimeout(r, 500))
      const j = await api('/jobs/' + job.id)
      if (j.status === 'done') {
        selected.value = await api('/articles/' + id)
        details.value[id] = selected.value
        try { localStorage.setItem(detailKey, JSON.stringify(details.value)) } catch { /* quota/privacy */ }
        await loadArticles()
        return
      }
      if (j.status === 'failed' || j.status === 'dead') throw new Error('全文抓取失败，已保留原文')
    }
    throw new Error('全文抓取超时')
  } catch (e) {
    error.value = e.message
  } finally {
    fulltextBusy.value = false
  }
}

async function addFeed() {
  const url = addURL.value.trim()
  if (!url) return
  busy.value = true
  error.value = ''
  try {
    await api('/subscriptions', { method: 'POST', body: JSON.stringify({ url }) })
    addURL.value = ''
    for (let i = 0; i < 6; i++) {
      await new Promise(r => setTimeout(r, 700))
      await loadAll()
      if (articles.value.length) break
    }
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

async function refresh() {
  busy.value = true
  error.value = ''
  try {
    await flushOutbox()
    const targets = selectedSub.value ? subs.value.filter(s => s.id === selectedSub.value) : subs.value
    await Promise.all(targets.map(s => api('/subscriptions/' + s.id + '/refresh', { method: 'POST' })))
    for (let i = 0; i < 4; i++) {
      await new Promise(r => setTimeout(r, 800))
      await loadAll()
    }
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

function fmt(t) {
  if (!t) return ''
  const d = new Date(t)
  if (Number.isNaN(d.getTime())) return ''
  return d.toLocaleString('zh-CN', { month: '2-digit', day: '2-digit', hour: '2-digit', minute: '2-digit' })
}

onMounted(async () => {
  try { theme.value = localStorage.getItem(themeKey) || 'dark' } catch { /* privacy */ }
  applyTheme()
  outboxQueue.value = loadOutbox()
  useCache()
  const cachedUser = localStorage.getItem(userKey)
  if (cachedUser) {
    try { user.value = JSON.parse(cachedUser) } catch { /* ignore */ }
  }
  window.addEventListener('online', () => { offline.value = false; flushOutbox() })
  window.addEventListener('offline', () => { offline.value = true })
  window.setInterval(() => { if (outboxQueue.value.length) flushOutbox() }, 10000)
  try {
    const token = new URLSearchParams(window.location.search).get('token')
    if (token) resetToken.value = token
  } catch { /* no URL access */ }
  if (resetToken.value) {
    loading.value = false
    return
  }
  await loadMeta()
  if (needsSetup.value) {
    loading.value = false
    return
  }
  try {
    user.value = await api('/me')
    try { localStorage.setItem(userKey, JSON.stringify(user.value)) } catch { /* quota/privacy */ }
    offline.value = false
    await loadAll()
    await flushOutbox()
  } catch {
    if (user.value) {
      offline.value = true
    }
  }
})
</script>

<template>
  <SetupView v-if="needsSetup" :api="api" :site-name="siteName" @done="onAuthenticated" />
  <ResetPasswordView
    v-else-if="resetToken"
    :api="api"
    :token="resetToken"
    @done="clearResetToken"
  />
  <ForgotPasswordView
    v-else-if="!user && authMode === 'forgot'"
    :api="api"
    :site-name="siteName"
    @back="authMode = 'login'"
  />
  <RegisterView
    v-else-if="!user && authMode === 'register'"
    :api="api"
    :site-name="siteName"
    @done="onAuthenticated"
    @back="authMode = 'login'"
  />
  <main v-else-if="!user" class="login">
    <form class="login-card" @submit.prevent="login">
      <h1>{{ siteName }}</h1>
      <p class="muted">自托管、离线优先的阅读器</p>
      <label>邮箱<input v-model="email" type="email" autocomplete="username" placeholder="admin@example.com" required /></label>
      <label>密码<input v-model="password" type="password" autocomplete="current-password" required /></label>
      <button :disabled="busy">{{ busy ? '登录中…' : '登录' }}</button>
      <button type="button" class="ghost" @click="authMode = 'forgot'">忘记密码</button>
      <button v-if="allowRegistration" type="button" class="ghost" @click="authMode = 'register'">创建账户</button>
      <p v-if="error" class="error">{{ error }}</p>
    </form>
  </main>

  <div v-else class="shell" :class="{ single: view !== 'articles' }">
    <header class="topbar">
      <strong class="brand">RSS</strong>
      <button v-if="view === 'articles'" class="ghost menu-button" type="button" aria-label="打开订阅导航" @click="mobileNav = !mobileNav">☰</button>
      <input v-if="view === 'articles'" v-model="query" class="search" placeholder="搜索标题 / 正文" @input="onSearchInput" />
      <button class="ghost" type="button" :aria-label="theme === 'dark' ? '切换浅色主题' : '切换深色主题'" @click="toggleTheme">{{ theme === 'dark' ? '浅色' : '深色' }}</button>
      <button v-if="view === 'articles'" class="ghost" type="button" :disabled="busy" @click="refresh">{{ busy ? '刷新中…' : '刷新' }}</button>
      <button v-if="user.role === 'admin'" class="ghost" type="button" :class="{ active: view === 'admin' }" @click="view = view === 'admin' ? 'articles' : 'admin'">管理</button>
      <button class="ghost" type="button" :class="{ active: view === 'account' }" @click="view = view === 'account' ? 'articles' : 'account'">账户</button>
      <button class="ghost" type="button" @click="logout">退出</button>
      <span v-if="offline" class="badge">离线</span>
      <span v-if="pending" class="badge badge-pending">{{ pending }} 待同步</span>
      <span class="badge">{{ unreadCount }} 未读</span>
    </header>

    <aside v-if="view === 'articles'" class="sidebar" :class="{ open: mobileNav }" :data-state="mobileNav ? 'expanded' : 'collapsed'">
      <button class="nav" :class="{ active: !selectedSub }" @click="selectSub('')">
        全部文章<span>{{ articles.length }}</span>
      </button>
      <div class="filters">
        <button :class="{ active: stateFilter === 'all' }" @click="setFilter('all')">全部</button>
        <button :class="{ active: stateFilter === 'unread' }" @click="setFilter('unread')">未读</button>
        <button :class="{ active: stateFilter === 'starred' }" @click="setFilter('starred')">收藏</button>
      </div>
      <p class="section">订阅</p>
      <button
        v-for="s in subs"
        :key="s.id"
        class="nav sub"
        :class="{ active: selectedSub === s.id }"
        @click="selectSub(s.id)"
      >
        <span class="sub-title">{{ s.title }}</span>
        <span v-if="s.websub_status === 'active'" class="live">实时</span>
        <span v-else-if="s.websub_status === 'pending'" class="live pending">待验证</span>
        <span>{{ s.unread_count }}</span>
      </button>
      <form class="add" @submit.prevent="addFeed">
        <input v-model="addURL" placeholder="https://example.com/feed.xml" />
        <button :disabled="busy">订阅</button>
      </form>
    </aside>
    <div v-if="view === 'articles' && mobileNav" class="scrim" @click="mobileNav = false"></div>

    <section v-if="view === 'articles'" class="list">
      <div v-if="loading" class="empty">加载中…</div>
      <div v-else-if="!filtered.length" class="empty">没有文章。粘贴一个 Feed URL 开始。</div>
      <article
        v-for="a in filtered"
        :key="a.id"
        class="item"
        :class="{ selected: selected && selected.id === a.id, unread: !a.is_read, pending: a.pending_read || a.pending_starred }"
        @click="openArticle(a)"
      >
        <div class="item-title">{{ a.title }}</div>
        <div class="item-meta">
          <span>{{ a.author || '未知作者' }}</span>
          <span>{{ fmt(a.published_at) }}</span>
          <span v-if="a.pending_read || a.pending_starred" class="sync-state">待同步</span>
          <button class="star" type="button" :aria-label="a.is_starred ? '取消收藏' : '收藏'" :class="{ on: a.is_starred }" @click="toggleStar(a, $event)">★</button>
        </div>
      </article>
    </section>

    <section v-if="view === 'articles'" class="reader" :class="{ open: !!selected }">
      <button class="reader-back" type="button" @click="selected = null">← 返回列表</button>
      <div v-if="!selected" class="empty">选择一篇文章</div>
      <template v-else>
        <h2>{{ selected.title }}</h2>
        <p class="byline">
          <span>{{ selected.author || '未知作者' }}</span>
          <span>{{ fmt(selected.published_at) }}</span>
          <a :href="selected.url" target="_blank" rel="noreferrer noopener">原文</a>
        </p>
        <div class="reader-actions">
          <button v-if="selected.fulltext_status !== 'available'" type="button" class="secondary" :disabled="fulltextBusy" @click="requestFulltext">
            {{ fulltextBusy ? '抓取中…' : '抓取全文' }}
          </button>
          <span v-else class="fulltext-ready">已使用全文</span>
        </div>
        <div class="content" v-html="selected.content_html || '<p>' + (selected.summary || '') + '</p>'"></div>
      </template>
    </section>

    <AccountView
      v-if="view === 'account'"
      :api="api"
      :user="user"
      @logout="logout"
    />
    <AdminView
      v-else-if="view === 'admin' && user.role === 'admin'"
      :api="api"
      :current-user="user"
    />

    <p v-if="error" class="toast" @click="error = ''">{{ error }}</p>
  </div>
</template>
