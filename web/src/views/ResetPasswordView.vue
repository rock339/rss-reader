<script setup>
import { ref } from 'vue'

const props = defineProps({
  api: { type: Function, required: true },
  token: { type: String, required: true }
})
const emit = defineEmits(['done'])

const password = ref('')
const confirm = ref('')
const busy = ref(false)
const error = ref('')
const done = ref(false)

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
    await props.api('/auth/password-reset', {
      method: 'POST',
      body: JSON.stringify({ token: props.token, new_password: password.value })
    })
    done.value = true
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
      <h1>设置新密码</h1>
      <p class="muted">重置链接 30 分钟内有效，且只能使用一次。</p>
      <template v-if="!done">
        <label>新密码<input v-model="password" type="password" autocomplete="new-password" minlength="8" required /></label>
        <label>确认新密码<input v-model="confirm" type="password" autocomplete="new-password" required /></label>
        <button :disabled="busy">{{ busy ? '保存中…' : '保存新密码' }}</button>
      </template>
      <p v-else class="ok">密码已更新，所有旧会话已退出，请使用新密码登录。</p>
      <button type="button" class="ghost" @click="$emit('done')">返回登录</button>
      <p v-if="error" class="error">{{ error }}</p>
    </form>
  </main>
</template>
