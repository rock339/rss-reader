<script setup>
import { onMounted, ref } from 'vue'
import { fmtDateTime, roleLabel, statusLabel } from '../format.js'

const props = defineProps({
  api: { type: Function, required: true },
  currentUser: { type: Object, required: true }
})

const tab = ref('users')
const error = ref('')
const notice = ref('')

const users = ref([])
const nextCursor = ref('')
const q = ref('')
const status = ref('')
const loadingUsers = ref(false)
const newUser = ref({ email: '', password: '', role: 'user' })

const settings = ref({ site_name: '', allow_registration: false })
const settingsBusy = ref(false)
const resetLink = ref('')
const resetToken = ref('')

const auditKind = ref('actions')
const auditEntries = ref([])
const auditCursor = ref('')
const auditBusy = ref(false)

async function loadUsers(reset = true) {
  loadingUsers.value = true
  error.value = ''
  try {
    const params = new URLSearchParams({ limit: '20' })
    if (q.value.trim()) params.set('q', q.value.trim())
    if (status.value) params.set('status', status.value)
    if (!reset && nextCursor.value) params.set('cursor', nextCursor.value)
    const data = await props.api('/admin/users?' + params.toString())
    users.value = reset ? (data.items || []) : [...users.value, ...(data.items || [])]
    nextCursor.value = data.next_cursor || ''
  } catch (e) {
    error.value = e.message
  } finally {
    loadingUsers.value = false
  }
}

async function createUser() {
  error.value = ''
  notice.value = ''
  try {
    await props.api('/admin/users', {
      method: 'POST',
      body: JSON.stringify(newUser.value)
    })
    newUser.value = { email: '', password: '', role: 'user' }
    notice.value = '用户已创建'
    await loadUsers(true)
  } catch (e) {
    error.value = e.message
  }
}

function isSelf(user) {
  return user.id === props.currentUser.id
}

async function patchUser(user, patch) {
  error.value = ''
  notice.value = ''
  try {
    const updated = await props.api('/admin/users/' + user.id, {
      method: 'PATCH',
      body: JSON.stringify(patch)
    })
    users.value = users.value.map(u => (u.id === updated.id ? updated : u))
  } catch (e) {
    error.value = e.message
  }
}

function toggleStatus(user) {
  patchUser(user, { status: user.status === 'active' ? 'disabled' : 'active' })
}

function toggleRole(user) {
  patchUser(user, { role: user.role === 'admin' ? 'user' : 'admin' })
}

async function removeUser(user) {
  if (!window.confirm(`删除用户 ${user.email}？其登录会话会立即失效。`)) return
  error.value = ''
  try {
    await props.api('/admin/users/' + user.id, { method: 'DELETE' })
    users.value = users.value.filter(u => u.id !== user.id)
    notice.value = '用户已删除'
  } catch (e) {
    error.value = e.message
  }
}

async function issueReset(user) {
  error.value = ''
  notice.value = ''
  resetLink.value = ''
  resetToken.value = ''
  try {
    const data = await props.api('/admin/users/' + user.id + '/password-reset', { method: 'POST' })
    resetLink.value = data.reset_url
    resetToken.value = data.token
    notice.value = `已为 ${user.email} 生成一次性重置链接（30 分钟有效）`
  } catch (e) {
    error.value = e.message
  }
}

async function loadSettings() {
  error.value = ''
  try {
    settings.value = await props.api('/admin/settings')
  } catch (e) {
    error.value = e.message
  }
}

async function saveSettings() {
  settingsBusy.value = true
  error.value = ''
  notice.value = ''
  try {
    settings.value = await props.api('/admin/settings', {
      method: 'PATCH',
      body: JSON.stringify({
        site_name: settings.value.site_name,
        allow_registration: settings.value.allow_registration
      })
    })
    notice.value = '设置已保存'
  } catch (e) {
    error.value = e.message
  } finally {
    settingsBusy.value = false
  }
}

async function loadAudit(reset = true) {
  auditBusy.value = true
  error.value = ''
  try {
    const path = auditKind.value === 'actions' ? '/admin/audit-log' : '/admin/auth-audit'
    const params = new URLSearchParams({ limit: '20' })
    if (!reset && auditCursor.value) params.set('cursor', auditCursor.value)
    const data = await props.api(path + '?' + params.toString())
    auditEntries.value = reset ? (data.items || []) : [...auditEntries.value, ...(data.items || [])]
    auditCursor.value = data.next_cursor || ''
  } catch (e) {
    error.value = e.message
  } finally {
    auditBusy.value = false
  }
}

function switchTab(next) {
  tab.value = next
  error.value = ''
  notice.value = ''
  if (next === 'settings') loadSettings()
  if (next === 'audit') {
    auditEntries.value = []
    auditCursor.value = ''
    loadAudit(true)
  }
}

function switchAudit(kind) {
  auditKind.value = kind
  auditEntries.value = []
  auditCursor.value = ''
  loadAudit(true)
}

onMounted(() => loadUsers(true))
</script>

<template>
  <section class="page">
    <div class="page-inner">
      <header class="page-head">
        <h2>管理后台</h2>
        <p class="muted">用户、系统设置与审计</p>
      </header>

      <nav class="tabs">
        <button :class="{ active: tab === 'users' }" type="button" @click="switchTab('users')">用户</button>
        <button :class="{ active: tab === 'settings' }" type="button" @click="switchTab('settings')">设置</button>
        <button :class="{ active: tab === 'audit' }" type="button" @click="switchTab('audit')">审计</button>
      </nav>

      <p v-if="error" class="error">{{ error }}</p>
      <p v-if="notice" class="ok">{{ notice }}</p>

      <template v-if="tab === 'users'">
        <form class="filter-bar" @submit.prevent="loadUsers(true)">
          <input v-model="q" placeholder="按邮箱搜索" />
          <select v-model="status">
            <option value="">全部状态</option>
            <option value="active">正常</option>
            <option value="disabled">已停用</option>
          </select>
          <button :disabled="loadingUsers">查询</button>
        </form>

        <div class="table-wrap">
          <table class="table">
            <thead>
              <tr>
                <th>邮箱</th>
                <th>角色</th>
                <th>状态</th>
                <th>会话</th>
                <th>创建时间</th>
                <th>操作</th>
              </tr>
            </thead>
            <tbody>
              <tr v-for="u in users" :key="u.id">
                <td>{{ u.email }}<span v-if="isSelf(u)" class="badge">我</span></td>
                <td>{{ roleLabel(u.role) }}</td>
                <td>{{ statusLabel(u.status) }}</td>
                <td class="num">{{ u.active_sessions }}</td>
                <td class="num">{{ fmtDateTime(u.created_at) }}</td>
                <td>
                  <div class="row-actions">
                    <button class="ghost" type="button" :disabled="isSelf(u)" @click="toggleRole(u)">
                      {{ u.role === 'admin' ? '设为成员' : '设为管理员' }}
                    </button>
                    <button class="ghost" type="button" :disabled="isSelf(u)" @click="toggleStatus(u)">
                      {{ u.status === 'active' ? '停用' : '启用' }}
                    </button>
                    <button class="ghost" type="button" @click="issueReset(u)">重置密码</button>
                    <button class="ghost danger-text" type="button" :disabled="isSelf(u)" @click="removeUser(u)">删除</button>
                  </div>
                </td>
              </tr>
              <tr v-if="!users.length">
                <td colspan="6" class="empty">没有匹配的用户</td>
              </tr>
            </tbody>
          </table>
        </div>
        <button v-if="nextCursor" class="ghost" type="button" :disabled="loadingUsers" @click="loadUsers(false)">加载更多</button>

        <div v-if="resetLink" class="panel">
          <h3>一次性重置链接</h3>
          <input :value="resetLink" readonly />
          <p class="muted">30 分钟内有效且只能使用一次；默认邮件发送写入服务端日志，也可直接把链接交给用户。</p>
          <p class="muted">token: <code>{{ resetToken }}</code></p>
        </div>

        <div class="panel">
          <h3>新建用户</h3>
          <form class="form-grid" @submit.prevent="createUser">
            <label>邮箱<input v-model="newUser.email" type="email" required /></label>
            <label>初始密码<input v-model="newUser.password" type="password" minlength="8" required /></label>
            <label>角色
              <select v-model="newUser.role">
                <option value="user">成员</option>
                <option value="admin">管理员</option>
              </select>
            </label>
            <button>创建用户</button>
          </form>
        </div>
      </template>

      <template v-else-if="tab === 'settings'">
        <div class="panel">
          <h3>系统设置</h3>
          <form class="form-grid" @submit.prevent="saveSettings">
            <label>站点名称<input v-model="settings.site_name" maxlength="80" /></label>
            <label class="checkbox">
              <input v-model="settings.allow_registration" type="checkbox" />
              开放自助注册
            </label>
            <button :disabled="settingsBusy">{{ settingsBusy ? '保存中…' : '保存设置' }}</button>
          </form>
          <p class="muted">关闭注册后，仅管理员可在「用户」中创建账户。</p>
        </div>
      </template>

      <template v-else>
        <div class="filter-bar">
          <button type="button" class="ghost" :class="{ active: auditKind === 'actions' }" @click="switchAudit('actions')">操作审计</button>
          <button type="button" class="ghost" :class="{ active: auditKind === 'logins' }" @click="switchAudit('logins')">登录审计</button>
        </div>

        <ul class="rows">
          <li v-for="entry in auditEntries" :key="entry.id" class="row">
            <div class="row-main">
              <strong v-if="auditKind === 'actions'">{{ entry.action }}<span v-if="entry.target_type" class="muted"> · {{ entry.target_type }}</span></strong>
              <strong v-else>{{ entry.email || '（未知邮箱）' }}</strong>
              <span class="muted">
                <template v-if="auditKind === 'actions'">
                  {{ entry.detail || entry.target_id }} · {{ fmtDateTime(entry.created_at) }}
                </template>
                <template v-else>
                  {{ entry.success ? '成功' : '失败（' + entry.reason + '）' }} · {{ fmtDateTime(entry.created_at) }}
                </template>
              </span>
            </div>
          </li>
          <li v-if="!auditEntries.length" class="empty">暂无记录</li>
        </ul>
        <button v-if="auditCursor" class="ghost" type="button" :disabled="auditBusy" @click="loadAudit(false)">加载更多</button>
      </template>
    </div>
  </section>
</template>
