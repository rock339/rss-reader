<script setup>
import { onMounted, ref } from 'vue'
import { fmtDateTime, roleLabel } from '../format.js'

const props = defineProps({
  api: { type: Function, required: true },
  user: { type: Object, required: true }
})
const emit = defineEmits(['logout'])

const sessions = ref([])
const tokens = ref([])
const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const dangerPassword = ref('')
const busy = ref(false)
const error = ref('')
const notice = ref('')

async function load() {
  error.value = ''
  try {
    const [s, t] = await Promise.all([props.api('/me/sessions'), props.api('/me/tokens')])
    sessions.value = s.items || []
    tokens.value = t.items || []
  } catch (e) {
    error.value = e.message
  }
}

onMounted(load)

async function changePassword() {
  notice.value = ''
  error.value = ''
  if (newPassword.value !== confirmPassword.value) {
    error.value = '两次输入的新密码不一致'
    return
  }
  if (newPassword.value.length < 8) {
    error.value = '新密码至少 8 个字符'
    return
  }
  busy.value = true
  try {
    await props.api('/me/password', {
      method: 'POST',
      body: JSON.stringify({ current_password: currentPassword.value, new_password: newPassword.value })
    })
    currentPassword.value = ''
    newPassword.value = ''
    confirmPassword.value = ''
    notice.value = '密码已更新，其他设备已退出登录'
    await load()
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

async function revokeSession(session) {
  error.value = ''
  try {
    await props.api('/me/sessions/' + session.id, { method: 'DELETE' })
    if (session.current) {
      emit('logout')
      return
    }
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function revokeOthers() {
  error.value = ''
  try {
    const data = await props.api('/me/sessions', { method: 'DELETE' })
    notice.value = `已吊销 ${data.revoked || 0} 个其他会话`
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function revokeToken(token) {
  error.value = ''
  try {
    await props.api('/auth/tokens/' + token.id, { method: 'DELETE' })
    await load()
  } catch (e) {
    error.value = e.message
  }
}

async function disableAccount() {
  if (!dangerPassword.value) {
    error.value = '请输入当前密码以确认'
    return
  }
  busy.value = true
  try {
    await props.api('/me', {
      method: 'PATCH',
      body: JSON.stringify({ status: 'disabled', password: dangerPassword.value })
    })
    emit('logout')
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}

async function deleteAccount() {
  if (!dangerPassword.value) {
    error.value = '请输入当前密码以确认'
    return
  }
  if (!window.confirm('删除后无法登录，已读/收藏等数据将保留在数据库中。确定删除？')) return
  busy.value = true
  try {
    await props.api('/me', {
      method: 'DELETE',
      body: JSON.stringify({ password: dangerPassword.value })
    })
    emit('logout')
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <section class="page">
    <div class="page-inner">
      <header class="page-head">
        <h2>账户</h2>
        <p class="muted">{{ user.email }} · {{ roleLabel(user.role) }}</p>
      </header>

      <p v-if="error" class="error">{{ error }}</p>
      <p v-if="notice" class="ok">{{ notice }}</p>

      <div class="panel">
        <h3>修改密码</h3>
        <form class="form-grid" @submit.prevent="changePassword">
          <label>当前密码<input v-model="currentPassword" type="password" autocomplete="current-password" required /></label>
          <label>新密码<input v-model="newPassword" type="password" autocomplete="new-password" minlength="8" required /></label>
          <label>确认新密码<input v-model="confirmPassword" type="password" autocomplete="new-password" required /></label>
          <button :disabled="busy">保存新密码</button>
        </form>
      </div>

      <div class="panel">
        <div class="panel-head">
          <h3>登录会话</h3>
          <button class="ghost" type="button" @click="revokeOthers">吊销其他会话</button>
        </div>
        <ul class="rows">
          <li v-for="s in sessions" :key="s.id" class="row">
            <div class="row-main">
              <strong>{{ s.user_agent || '未知设备' }}</strong>
              <span class="muted">最近活动 {{ fmtDateTime(s.last_seen_at || s.created_at) }}</span>
            </div>
            <span v-if="s.current" class="badge">当前</span>
            <button v-else class="ghost" type="button" @click="revokeSession(s)">吊销</button>
          </li>
          <li v-if="!sessions.length" class="empty">没有活动会话</li>
        </ul>
      </div>

      <div class="panel">
        <h3>设备令牌</h3>
        <ul class="rows">
          <li v-for="t in tokens" :key="t.id" class="row">
            <div class="row-main">
              <strong>{{ t.name }}</strong>
              <span class="muted">创建 {{ fmtDateTime(t.created_at) }} · 最近使用 {{ fmtDateTime(t.last_used_at) || '未使用' }}</span>
            </div>
            <button class="ghost" type="button" @click="revokeToken(t)">吊销</button>
          </li>
          <li v-if="!tokens.length" class="empty">没有设备令牌</li>
        </ul>
      </div>

      <div class="panel panel-danger">
        <h3>危险操作</h3>
        <p class="muted">停用后无法登录，可联系管理员恢复；删除后账号不可恢复。</p>
        <label>当前密码<input v-model="dangerPassword" type="password" autocomplete="current-password" /></label>
        <div class="row-actions">
          <button class="danger" type="button" :disabled="busy" @click="disableAccount">停用账户</button>
          <button class="danger" type="button" :disabled="busy" @click="deleteAccount">删除账户</button>
        </div>
      </div>

      <button class="ghost" type="button" @click="$emit('logout')">退出登录</button>
    </div>
  </section>
</template>
