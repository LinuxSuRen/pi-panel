<script setup>
import { onMounted, ref } from 'vue'
import { getSSO, login } from '../api'

const emit = defineEmits(['success'])

const username = ref('admin')
const password = ref('')
const loading = ref(false)
const error = ref('')
const passwordInput = ref(null)
const ssoEnabled = ref(false)

onMounted(async () => {
  if (passwordInput.value) passwordInput.value.focus()
  try {
    const info = await getSSO()
    ssoEnabled.value = Boolean(info && info.enabled)
  } catch {
    // 单点登录探测失败时仍可使用本地密码登录
  }
})

async function submit() {
  error.value = ''
  if (!username.value.trim() || !password.value) {
    error.value = '请输入用户名和密码'
    return
  }
  loading.value = true
  try {
    const user = await login(username.value.trim(), password.value)
    password.value = ''
    emit('success', user)
  } catch (err) {
    error.value = err.message
  } finally {
    loading.value = false
  }
}
</script>

<template>
  <div class="center-screen">
    <section class="auth-panel">
      <div class="auth-brand">
        <img src="/logo.svg" alt="pi-panel logo" />
        <div>
          <h1>pi-panel</h1>
          <p>树莓派设备管理面板</p>
        </div>
      </div>

      <form class="auth-form" @submit.prevent="submit">
        <label class="field">
          用户名
          <input
            v-model="username"
            name="username"
            autocomplete="username"
            autocapitalize="off"
            spellcheck="false"
          />
        </label>
        <label class="field">
          密码
          <input
            ref="passwordInput"
            v-model="password"
            name="password"
            type="password"
            autocomplete="current-password"
          />
        </label>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
        <button class="btn btn--primary btn--block" type="submit" :disabled="loading">
          {{ loading ? '正在登录…' : '登录' }}
        </button>
      </form>

      <a
        v-if="ssoEnabled"
        class="btn btn--ghost btn--block sso-login"
        href="/oauth/login"
      >
        使用门户单点登录
      </a>

      <p class="auth-hint">
        首次启动的初始密码保存在服务端数据目录的
        <code>initial-admin-password</code> 文件中，登录后请立即修改。
      </p>
    </section>
    <p class="auth-foot">
      <a href="https://github.com/LinuxSuRen/pi-panel" target="_blank" rel="noopener">LinuxSuRen/pi-panel</a>
      · GPIO · 传感器 · 系统监控
    </p>
  </div>
</template>
