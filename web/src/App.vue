<script setup>
import { computed, onMounted, onUnmounted, ref } from 'vue'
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
import { fmtArticleTime } from './format.js'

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
const articleCursor = ref('')
const hasMoreArticles = ref(false)
const loadingMore = ref(false)
let articleRequestSeq = 0
let loadAllSeq = 0
let syncPromise = null
let syncUserId = ''
let syncSeq = 0
let authGeneration = 0
let disposed = false
let onlineHandler = null
let offlineHandler = null
let visibilityHandler = null
let outboxTimer = null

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
    clearSyncUser()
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

function mergeServerArticles(items, append = false) {
  const previous = new Map(articles.value.map(a => [a.id, a]))
  const merged = append ? [...articles.value] : []
  const positions = new Map(merged.map((a, index) => [a.id, index]))
  for (const a of items || []) {
    if (!a || !a.id) continue
    const old = previous.get(a.id)
    let next = a
    if (old && (old.pending_read || old.pending_starred)) {
      next = {
        ...a,
        is_read: old.is_read,
        is_starred: old.is_starred,
        pending_read: old.pending_read,
        pending_starred: old.pending_starred
      }
    }
    if (positions.has(a.id)) merged[positions.get(a.id)] = next
    else {
      positions.set(a.id, merged.length)
      merged.push(next)
    }
  }
  if (!append) {
    for (const [id, old] of previous) {
      if ((old.pending_read || old.pending_starred) && !positions.has(id)) {
        merged.unshift(old)
        positions.set(id, 0)
      }
    }
  }
  return merged
}

function saveArticleCache() {
  try { localStorage.setItem(cacheKey, JSON.stringify(articles.value)) } catch { /* quota/privacy */ }
}

const syncCursorPrefix = 'rss-reader-sync-seq-v1:'
let articleServerSeq = 0
let fullListServerSeq = 0
let syncCursorKnown = false

function syncCursorKey(uid) {
  return syncCursorPrefix + uid
}

function readSyncCursor(uid) {
  try {
    const raw = localStorage.getItem(syncCursorKey(uid))
    if (raw === null) return null
    const value = Number(raw)
    return Number.isSafeInteger(value) && value >= 0 ? value : 0
  } catch {
    return null
  }
}

function saveSyncCursor() {
  if (!syncUserId) return
  try { localStorage.setItem(syncCursorKey(syncUserId), String(syncSeq)) } catch { /* quota/privacy */ }
}

function seqValue(value, fallback = 0) {
  const n = Number(value)
  return Number.isSafeInteger(n) && n >= 0 ? n : fallback
}

function activateUser(u) {
  authGeneration++
  user.value = u
  if (syncUserId !== u.id) {
    syncUserId = u.id
    const stored = readSyncCursor(u.id)
    syncSeq = stored ?? 0
    syncCursorKnown = stored !== null
    articleServerSeq = 0
    fullListServerSeq = 0
  }
}

function clearSyncUser() {
  authGeneration++
  syncUserId = ''
  syncSeq = 0
  syncCursorKnown = false
  articleServerSeq = 0
  fullListServerSeq = 0
  syncPromise = null
}

function hasPendingMutation(id) {
  return articles.value.some(a => a.id === id && (a.pending_read || a.pending_starred)) ||
    outboxQueue.value.some(op => op.article_id === id && op.state === 'pending')
}

function replaceArticle(id, next) {
  const index = articles.value.findIndex(a => a.id === id)
  if (index >= 0) {
    const items = [...articles.value]
    items[index] = next
    articles.value = items
  }
  if (selected.value?.id === id) selected.value = { ...selected.value, ...next }
}

function removeArticle(id) {
  // Keep an optimistic item until its queued mutation is acknowledged, just
  // like mergeServerArticles does for refreshed pages. The outbox still owns
  // the operation and will be replayed independently of the tombstone.
  if (hasPendingMutation(id)) return
  if (articles.value.some(a => a.id === id)) {
    articles.value = articles.value.filter(a => a.id !== id)
  }
  if (selected.value?.id === id) selected.value = null
}

function bulkTouchesCurrentList(bulk) {
  if (bulk.subscription_id) return !selectedSub.value || selectedSub.value === bulk.subscription_id
  if (bulk.folder_id) {
    if (!selectedSub.value) return true
    const sub = subs.value.find(s => s.id === selectedSub.value)
    return sub?.folder_id === bulk.folder_id
  }
  return true
}

async function applyChangePage(page) {
  let needsReload = false
  let changed = false
  for (const change of page.changes || []) {
    if (!change || !change.type) continue
    const id = change.id || change.article?.id || change.state?.article_id

    if (change.type === 'article') {
      changed = true
      if (change.op === 'delete' || !change.article) {
        removeArticle(id)
        continue
      }
      const old = articles.value.find(a => a.id === id)
      if (!old) {
        // The new article may match the current filter, but merging it directly
        // could also leak an item from another subscription/search result.
        needsReload = true
        continue
      }
      if (hasPendingMutation(id)) {
        replaceArticle(id, {
          ...change.article,
          is_read: old.is_read,
          is_starred: old.is_starred,
          state_version: old.state_version,
          pending_read: old.pending_read,
          pending_starred: old.pending_starred
        })
      } else {
        replaceArticle(id, change.article)
      }
      continue
    }

    if (change.type === 'article_state') {
      const st = change.state
      if (!st || !st.article_id) continue
      const old = articles.value.find(a => a.id === st.article_id)
      if (!old) {
        if (selected.value?.id === st.article_id && !hasPendingMutation(st.article_id)) {
          selected.value.is_read = st.is_read
          selected.value.is_starred = st.is_starred
          selected.value.state_version = st.version
        }
        // The article may have just entered the active unread/starred list
        // (or been restored from hidden retention); refetch authoritatively.
        needsReload = true
        continue
      }
      changed = true
      if (hasPendingMutation(st.article_id)) continue
      replaceArticle(st.article_id, {
        ...old,
        is_read: st.is_read,
        is_starred: st.is_starred,
        state_version: st.version
      })
      if ((stateFilter.value === 'unread' && st.is_read) ||
          (stateFilter.value === 'starred' && !st.is_starred)) {
        needsReload = true
      }
      continue
    }

    if (change.type === 'bulk_article_state') {
      changed = true
      if (change.bulk && bulkTouchesCurrentList(change.bulk)) needsReload = true
      continue
    }

    if (change.type === 'subscription') {
      changed = true
      if (change.op === 'delete' || !change.subscription) {
        subs.value = subs.value.filter(s => s.id !== id)
        if (selectedSub.value === id) {
          selectedSub.value = ''
          selected.value = null
          needsReload = true
        }
      } else {
        const index = subs.value.findIndex(s => s.id === id)
        if (index >= 0) {
          const items = [...subs.value]
          items[index] = { ...items[index], ...change.subscription }
          subs.value = items
        } else {
          subs.value = [...subs.value, change.subscription]
        }
      }
      continue
    }

    if (change.type === 'folder') {
      changed = true
      if (change.op === 'delete' || !change.folder) {
        folders.value = folders.value.filter(f => f.id !== id)
      } else {
        const index = folders.value.findIndex(f => f.id === id)
        if (index >= 0) {
          const items = [...folders.value]
          items[index] = { ...items[index], ...change.folder }
          folders.value = items
        } else {
          folders.value = [...folders.value, change.folder]
        }
      }
    }
  }

  if (changed) saveArticleCache()
  if (needsReload) return loadArticles()
  return true
}

async function resetFromSync(generation) {
  const ok = await loadAll()
  if (!ok || generation !== authGeneration || !user.value) return false
  // The article page's server_seq is captured by the same read as the visible
  // list. Starting changes there closes the gap between full reload and status.
  syncSeq = fullListServerSeq
  syncCursorKnown = true
  saveSyncCursor()
  return true
}

// Serialised, non-long-polling catch-up. Each visibility/login trigger shares
// an in-flight pull; auth generation prevents a previous account's response
// from touching the next account's state.
function syncChanges() {
  if (!user.value || disposed || syncPromise) return syncPromise || Promise.resolve()
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return Promise.resolve()
  const generation = authGeneration
  const uid = user.value.id
  if (syncUserId !== uid) {
    syncUserId = uid
    const stored = readSyncCursor(uid)
    syncSeq = stored ?? 0
    syncCursorKnown = stored !== null
    articleServerSeq = 0
  }

  const promise = (async () => {
    try {
      let currentSeq = null
      let oldestRetained = 1
      try {
        const status = await api('/sync/status')
        if (generation !== authGeneration || !user.value) return
        currentSeq = seqValue(status.current_seq)
        oldestRetained = seqValue(status.oldest_retained_seq, 1)
      } catch (e) {
        if (e.status === 401) throw e
        // changes remains authoritative; status is only an early reset hint.
      }

      if (!syncCursorKnown) {
        // loadAll just read a fresh first page; its server_seq is a safe
        // baseline, and changes after that seq close the list-vs-status race.
        syncSeq = fullListServerSeq || articleServerSeq
        syncCursorKnown = true
        saveSyncCursor()
      }
      if ((currentSeq !== null && syncSeq > currentSeq) || syncSeq < oldestRetained - 1) {
        const reset = await resetFromSync(generation)
        if (!reset) return
      }

      let didReset = false
      while (generation === authGeneration && user.value) {
        const since = syncSeq
        let page
        try {
          page = await api('/sync/changes?' + new URLSearchParams({
            since_seq: String(since),
            limit: '200'
          }).toString())
        } catch (e) {
          if ((e.status === 409 || e.status === 410) && !didReset) {
            didReset = true
            const reset = await resetFromSync(generation)
            if (!reset) return
            continue
          }
          throw e
        }
        if (generation !== authGeneration || !user.value) return

        const applied = await applyChangePage(page)
        if (generation !== authGeneration || !user.value || !applied) {
          // A superseded/failed list reload must not acknowledge this page.
          // Keep the old seq so a later visibility trigger replays it.
          return
        }

        const changes = Array.isArray(page.changes) ? page.changes : []
        const lastChangeSeq = changes.reduce((max, c) => Math.max(max, seqValue(c?.seq, since)), since)
        const next = page.next_seq === undefined || page.next_seq === null
          ? lastChangeSeq
          : seqValue(page.next_seq, -1)
        if (next < since || (page.has_more && next <= since)) {
          throw new Error('sync returned a non-advancing cursor')
        }
        syncSeq = next
        saveSyncCursor()
        if (!page.has_more) break
      }
      offline.value = false
    } catch (e) {
      if (generation !== authGeneration || e.status === 401) return
      // Background sync must not replace the reader or pop a blocking error.
      // Network failures keep cached content and will be retried on visibility
      // or the next online event; older servers without sync simply skip it.
      if (!e.status) offline.value = true
    } finally {
      if (syncPromise === promise) syncPromise = null
    }
  })()
  syncPromise = promise
  return promise
}

async function login() {
  error.value = ''
  busy.value = true
  try {
    const data = await api('/auth/login', {
      method: 'POST',
      body: JSON.stringify({ email: email.value, password: password.value })
    })
    activateUser(data.user)
    authMode.value = 'login'
    view.value = 'articles'
    try { localStorage.setItem(userKey, JSON.stringify(data.user)) } catch { /* quota/privacy */ }
    const loaded = await loadAll()
    await flushOutbox()
    if (loaded) await syncChanges()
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
  activateUser(u)
  needsSetup.value = false
  authMode.value = 'login'
  view.value = 'articles'
  try { localStorage.setItem(userKey, JSON.stringify(u)) } catch { /* quota/privacy */ }
  loadAll().then(loaded => loaded ? flushOutbox().then(() => syncChanges()) : false)
    .catch(() => { /* offline cache stays */ })
}

async function logout() {
  try {
    await api('/auth/logout', { method: 'POST' })
  } catch {
    // Session may already be revoked; local state is cleared regardless.
  }
  clearSyncUser()
  view.value = 'articles'
  selected.value = null
  try { localStorage.removeItem(userKey) } catch { /* privacy */ }
}

async function loadAll() {
  const generation = ++loadAllSeq
  loading.value = true
  try {
    // Capture the article page's server_seq before reading folders/subs.
    // Changes replayed from that seq therefore cover the subscription reads
    // as well as any updates between the two request groups.
    const articlesCurrent = await loadArticles()
    if (generation !== loadAllSeq || !user.value || !articlesCurrent) return false
    fullListServerSeq = articleServerSeq
    const [f, s] = await Promise.all([api('/folders'), api('/subscriptions')])
    if (generation !== loadAllSeq || !user.value) return false
    folders.value = f.items || []
    subs.value = s.items || []
    offline.value = false
    return true
  } catch (e) {
    if (generation === loadAllSeq && user.value) {
      offline.value = true
      if (!articles.value.length) error.value = e.message
    }
    return false
  } finally {
    if (generation === loadAllSeq) loading.value = false
  }
}

function articleParams(cursor = '') {
  const params = new URLSearchParams({ limit: '100', state: stateFilter.value })
  if (selectedSub.value) params.set('subscription_id', selectedSub.value)
  const q = query.value.trim()
  if (q.length >= 3) params.set('q', q)
  if (cursor) params.set('cursor', cursor)
  return params
}

async function loadArticles() {
  const generation = ++articleRequestSeq
  articleCursor.value = ''
  hasMoreArticles.value = false
  loadingMore.value = false
  let data
  try {
    data = await api('/articles?' + articleParams().toString())
  } catch (e) {
    if (generation !== articleRequestSeq) return false
    throw e
  }
  if (generation !== articleRequestSeq || !user.value) return false
  articles.value = mergeServerArticles(data.items)
  articleServerSeq = seqValue(data.server_seq, articleServerSeq)
  articleCursor.value = data.next_cursor || ''
  hasMoreArticles.value = !!data.next_cursor
  saveArticleCache()
  return true
}

async function loadMoreArticles() {
  const cursor = articleCursor.value
  if (!cursor || loadingMore.value || !hasMoreArticles.value) return
  const generation = articleRequestSeq
  loadingMore.value = true
  error.value = ''
  try {
    const data = await api('/articles?' + articleParams(cursor).toString())
    if (generation !== articleRequestSeq || !user.value) return
    articles.value = mergeServerArticles(data.items, true)
    articleCursor.value = data.next_cursor || ''
    hasMoreArticles.value = !!data.next_cursor
    saveArticleCache()
  } catch (e) {
    if (generation === articleRequestSeq && user.value) error.value = e.message
  } finally {
    if (generation === articleRequestSeq) loadingMore.value = false
  }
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
  // Invalidate immediately: a response already in flight must not populate the
  // list (or expose its old cursor) during the debounce window.
  articleRequestSeq++
  articleCursor.value = ''
  hasMoreArticles.value = false
  loadingMore.value = false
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

onMounted(async () => {
  try { theme.value = localStorage.getItem(themeKey) || 'dark' } catch { /* privacy */ }
  applyTheme()
  outboxQueue.value = loadOutbox()
  useCache()
  const cachedUser = localStorage.getItem(userKey)
  if (cachedUser) {
    try {
      const parsed = JSON.parse(cachedUser)
      if (parsed?.id) activateUser(parsed)
    } catch { /* ignore */ }
  }
  onlineHandler = () => {
    offline.value = false
    flushOutbox()
    if (user.value) syncChanges()
  }
  offlineHandler = () => { offline.value = true }
  visibilityHandler = () => {
    if (document.visibilityState === 'visible' && user.value) syncChanges()
  }
  window.addEventListener('online', onlineHandler)
  window.addEventListener('offline', offlineHandler)
  document.addEventListener('visibilitychange', visibilityHandler)
  outboxTimer = window.setInterval(() => { if (outboxQueue.value.length) flushOutbox() }, 10000)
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
    const me = await api('/me')
    activateUser(me)
    try { localStorage.setItem(userKey, JSON.stringify(me)) } catch { /* quota/privacy */ }
    offline.value = false
    const loaded = await loadAll()
    await flushOutbox()
    if (loaded) await syncChanges()
  } catch {
    if (user.value) {
      offline.value = true
    }
  }
})

onUnmounted(() => {
  disposed = true
  authGeneration++
  articleRequestSeq++
  loadAllSeq++
  clearTimeout(searchTimer)
  clearInterval(outboxTimer)
  if (onlineHandler) window.removeEventListener('online', onlineHandler)
  if (offlineHandler) window.removeEventListener('offline', offlineHandler)
  if (visibilityHandler) document.removeEventListener('visibilitychange', visibilityHandler)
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
          <span>{{ fmtArticleTime(a.published_at, a.fetched_at) }}</span>
          <span v-if="a.pending_read || a.pending_starred" class="sync-state">待同步</span>
          <button class="star" type="button" :aria-label="a.is_starred ? '取消收藏' : '收藏'" :class="{ on: a.is_starred }" @click="toggleStar(a, $event)">★</button>
        </div>
      </article>
      <button
        v-if="hasMoreArticles"
        class="load-more secondary"
        type="button"
        :disabled="loadingMore"
        @click="loadMoreArticles"
      >
        {{ loadingMore ? '加载中…' : '加载更多' }}
      </button>
    </section>

    <section v-if="view === 'articles'" class="reader" :class="{ open: !!selected }">
      <button class="reader-back" type="button" @click="selected = null">← 返回列表</button>
      <div v-if="!selected" class="empty">选择一篇文章</div>
      <template v-else>
        <h2>{{ selected.title }}</h2>
        <p class="byline">
          <span>{{ selected.author || '未知作者' }}</span>
          <span>{{ fmtArticleTime(selected.published_at, selected.fetched_at) }}</span>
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

<style scoped>
.load-more {
  display: block;
  width: calc(100% - var(--ds-space-8));
  margin: var(--ds-space-4);
}
</style>
