<script setup>
import { ref } from 'vue'

const props = defineProps({
  api: { type: Function, required: true },
  siteName: { type: String, default: 'RSS Reader' }
})
const emit = defineEmits(['done', 'back'])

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
    const data = await props.api('/auth/register', {
      method: 'POST',
      body: JSON.stringify({ email: email.value, password: password.value })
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
      <p class="muted">创建账户</p>
      <label>邮箱<input v-model="email" type="email" autocomplete="username" required /></label>
      <label>密码<input v-model="password" type="password" autocomplete="new-password" minlength="8" required /></label>
      <label>确认密码<input v-model="confirm" type="password" autocomplete="new-password" required /></label>
      <button :disabled="busy">{{ busy ? '注册中…' : '注册' }}</button>
      <button type="button" class="ghost" @click="$emit('back')">已有账户，去登录</button>
      <p v-if="error" class="error">{{ error }}</p>
    </form>
  </main>
</template>
