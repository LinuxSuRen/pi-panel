<script setup>
import { onMounted, ref } from 'vue'
import { changePassword } from '../api'
import { notify } from '../toast'

const props = defineProps({
  forced: { type: Boolean, default: false }
})
const emit = defineEmits(['done', 'cancel', 'auth-error'])

const currentPassword = ref('')
const newPassword = ref('')
const confirmPassword = ref('')
const saving = ref(false)
const error = ref('')
const currentInput = ref(null)

onMounted(() => {
  if (currentInput.value) currentInput.value.focus()
})

async function submit() {
  error.value = ''
  if (!currentPassword.value) {
    error.value = '请输入当前密码'
    return
  }
  if (Array.from(newPassword.value).length < 10) {
    error.value = '新密码至少需要 10 个字符'
    return
  }
  if (newPassword.value !== confirmPassword.value) {
    error.value = '两次输入的新密码不一致'
    return
  }
  saving.value = true
  try {
    const user = await changePassword(currentPassword.value, newPassword.value)
    notify('密码已更新')
    emit('done', user)
  } catch (err) {
    if (err.code === 'unauthorized' || err.code === 'password_change_required') {
      emit('auth-error', err)
    } else {
      error.value = err.message
    }
  } finally {
    saving.value = false
  }
}
</script>

<template>
  <div class="center-screen">
    <section class="auth-panel">
      <div class="auth-brand">
        <img src="/logo.svg" alt="pi-panel logo" />
        <div>
          <h1>{{ props.forced ? '设置新密码' : '修改密码' }}</h1>
          <p>{{ props.forced ? '首次登录需要修改初始密码' : '更新管理员登录密码' }}</p>
        </div>
      </div>

      <p v-if="props.forced" class="field-hint" style="margin-bottom: 16px">
        修改成功后才能操作 GPIO。初始密码文件会在修改成功后自动删除。
      </p>

      <form class="auth-form" @submit.prevent="submit">
        <label class="field">
          当前密码
          <input
            ref="currentInput"
            v-model="currentPassword"
            type="password"
            autocomplete="current-password"
          />
        </label>
        <label class="field">
          新密码
          <input v-model="newPassword" type="password" autocomplete="new-password" />
        </label>
        <label class="field">
          确认新密码
          <input v-model="confirmPassword" type="password" autocomplete="new-password" />
        </label>
        <p class="field-hint">新密码至少 10 个字符。</p>
        <p v-if="error" class="form-error" role="alert">{{ error }}</p>
        <div class="auth-actions">
          <button
            v-if="!props.forced"
            class="btn btn--ghost"
            type="button"
            :disabled="saving"
            @click="emit('cancel')"
          >
            取消
          </button>
          <button class="btn btn--primary" type="submit" :disabled="saving">
            {{ saving ? '保存中…' : '保存新密码' }}
          </button>
        </div>
      </form>
    </section>
  </div>
</template>
