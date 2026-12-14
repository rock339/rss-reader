<script setup>
import { ref } from 'vue'

const props = defineProps({
  api: { type: Function, required: true },
  siteName: { type: String, default: 'RSS Reader' }
})
const emit = defineEmits(['done'])

const site = ref(props.siteName === 'RSS Reader' ? '' : props.siteName)
const email = ref('')
const password = ref('')
const confirm = ref('')
const busy = ref(false)
const error = ref('')

async function submit() {
  error.value = ''
  if (password.value !== confirm.value) {
    error.value = '两次输入的密码不一致'
    return
  }
  if (password.value.length < 8) {
    error.value = '密码至少 8 个字符'
    return
  }
  busy.value = true
  try {
    const data = await props.api('/setup', {
      method: 'POST',
      body: JSON.stringify({ email: email.value, password: password.value, site_name: site.value })
    })
    emit('done', data.user)
  } catch (e) {
    error.value = e.message
  } finally {
    busy.value = false
  }
}
</script>

<template>
  <main class="login">
    <form class="login-card" @submit.prevent="submit">
      <h1>{{ siteName }}</h1>
      <p class="muted">首次启动：创建管理员账户</p>
      <label>站点名称<input v-model="site" placeholder="RSS Reader" /></label>
      <label>管理员邮箱<input v-model="email" type="email" autocomplete="username" required /></label>
      <label>密码<input v-model="password" type="password" autocomplete="new-password" minlength="8" required /></label>
      <label>确认密码<input v-model="confirm" type="password" autocomplete="new-password" required /></label>
      <button :disabled="busy">{{ busy ? '创建中…' : '创建管理员' }}</button>
      <p v-if="error" class="error">{{ error }}</p>
    </form>
  </main>
</template>
