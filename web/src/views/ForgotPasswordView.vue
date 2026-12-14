<script setup>
import { ref } from 'vue'

const props = defineProps({
  api: { type: Function, required: true },
  siteName: { type: String, default: 'RSS Reader' }
})
const emit = defineEmits(['back'])

const email = ref('')
const busy = ref(false)
const error = ref('')
const sent = ref(false)

async function submit() {
  error.value = ''
  busy.value = true
  try {
    await props.api('/auth/password-reset/request', {
      method: 'POST',
      body: JSON.stringify({ email: email.value })
    })
    sent.value = true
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
      <p class="muted">重置密码</p>
      <template v-if="!sent">
        <label>邮箱<input v-model="email" type="email" autocomplete="username" required /></label>
        <button :disabled="busy">{{ busy ? '提交中…' : '发送重置链接' }}</button>
      </template>
      <p v-else class="ok">如果该邮箱存在，我们已生成重置链接（默认写入服务端日志，请联系管理员获取）。</p>
      <button type="button" class="ghost" @click="$emit('back')">返回登录</button>
      <p v-if="error" class="error">{{ error }}</p>
    </form>
  </main>
</template>
