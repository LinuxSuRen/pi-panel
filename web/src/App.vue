<script setup>
import { computed, onMounted, ref } from 'vue'
import { getGPIOs, getMe, getSystem, logout, setLevel } from './api'
import { notify } from './toast'
import LoginView from './components/LoginView.vue'
import PasswordView from './components/PasswordView.vue'
import GPIOCard from './components/GPIOCard.vue'
import AliasDialog from './components/AliasDialog.vue'
import ToastStack from './components/ToastStack.vue'

const booting = ref(true)
const bootError = ref('')
const me = ref(null)
const system = ref(null)
const gpios = ref([])
const loading = ref(false)
const loadError = ref('')
const view = ref('panel')
const forcedPassword = ref(false)
const aliasTarget = ref(null)
const pending = ref({})
const loggingOut = ref(false)

const enabledCount = computed(() => gpios.value.filter(gpio => gpio.level === 1).length)
const versionLabel = computed(() => {
  const version = system.value && system.value.version
  if (!version || version === 'dev') return 'dev'
  return version.startsWith('v') ? version : `v${version}`
})

onMounted(boot)

async function boot() {
  booting.value = true
  bootError.value = ''
  try {
    const user = await getMe()
    me.value = user
    if (user.must_change_password) {
      forcedPassword.value = true
      view.value = 'password'
      return
    }
    await loadPanel()
  } catch (error) {
    if (error.code === 'unauthorized') {
      me.value = null
      view.value = 'panel'
    } else {
      bootError.value = error.message
    }
  } finally {
    booting.value = false
  }
}

async function loadPanel() {
  loading.value = true
  loadError.value = ''
  try {
    const [info, list] = await Promise.all([getSystem(), getGPIOs()])
    system.value = info
    gpios.value = Array.isArray(list) ? list : []
  } catch (error) {
    if (!handleAuthError(error)) loadError.value = error.message
  } finally {
    loading.value = false
  }
}

function handleAuthError(error) {
  if (error.code === 'unauthorized') {
    me.value = null
    view.value = 'panel'
    forcedPassword.value = false
    aliasTarget.value = null
    notify('登录状态已失效，请重新登录', 'error')
    return true
  }
  if (error.code === 'password_change_required') {
    forcedPassword.value = true
    view.value = 'password'
    aliasTarget.value = null
    return true
  }
  return false
}

async function handleLogin(user) {
  me.value = user
  if (user.must_change_password) {
    forcedPassword.value = true
    view.value = 'password'
    return
  }
  forcedPassword.value = false
  view.value = 'panel'
  await loadPanel()
}

function handlePasswordDone(user) {
  me.value = user
  forcedPassword.value = false
  view.value = 'panel'
  loadPanel()
}

function handlePasswordCancel() {
  if (!forcedPassword.value) view.value = 'panel'
}

function openPassword() {
  forcedPassword.value = false
  view.value = 'password'
}

async function handleLogout() {
  loggingOut.value = true
  try {
    await logout()
  } catch {
    // Clearing local state is enough even if the session already expired.
  } finally {
    loggingOut.value = false
    me.value = null
    system.value = null
    gpios.value = []
    aliasTarget.value = null
    forcedPassword.value = false
    view.value = 'panel'
  }
}

async function togglePin(gpio) {
  if (pending.value[gpio.pin]) return
  const next = gpio.level === 1 ? 0 : 1
  pending.value = { ...pending.value, [gpio.pin]: true }
  try {
    const updated = await setLevel(gpio.pin, next)
    replacePin(updated)
    const name = updated.alias || `GPIO ${updated.pin}`
    notify(`${name} 已${updated.level === 1 ? '开启' : '关闭'}`)
  } catch (error) {
    if (!handleAuthError(error)) notify(error.message, 'error')
  } finally {
    const rest = { ...pending.value }
    delete rest[gpio.pin]
    pending.value = rest
  }
}

function replacePin(updated) {
  gpios.value = gpios.value.map(gpio => (gpio.pin === updated.pin ? updated : gpio))
}

function handleAliasSaved(updated) {
  replacePin(updated)
  aliasTarget.value = null
  notify(updated.alias ? `别名已保存为「${updated.alias}」` : '已清除别名')
}
</script>

<template>
  <ToastStack />

  <div v-if="booting" class="splash">
    <img src="/logo.svg" alt="pi-panel logo" />
    <h1>pi-panel</h1>
    <p>正在连接面板…</p>
    <div class="spinner" aria-hidden="true"></div>
  </div>

  <div v-else-if="bootError" class="splash">
    <img src="/logo.svg" alt="pi-panel logo" />
    <h1>无法连接面板服务</h1>
    <p>{{ bootError }}</p>
    <button class="btn btn--primary" type="button" @click="boot">重试</button>
  </div>

  <LoginView v-else-if="!me" @success="handleLogin" />

  <div v-else class="app-shell">
    <header class="topbar">
      <a
        class="topbar__brand"
        href="https://github.com/LinuxSuRen/pi-panel"
        target="_blank"
        rel="noopener"
      >
        <img class="topbar__logo" src="/logo.svg" alt="pi-panel logo" />
        <span class="topbar__title">
          <strong>pi-panel</strong>
          <small>树莓派 GPIO 管理面板</small>
        </span>
      </a>

      <div v-if="system" class="topbar__meta">
        <span class="chip">{{ system.model || system.hostname || 'Raspberry Pi' }}</span>
        <span class="chip chip--mono">{{ versionLabel }}</span>
      </div>

      <div class="topbar__actions">
        <button
          v-if="view === 'panel'"
          class="btn btn--ghost"
          type="button"
          @click="openPassword"
        >
          修改密码
        </button>
        <button class="btn btn--ghost" type="button" :disabled="loggingOut" @click="handleLogout">
          {{ loggingOut ? '退出中…' : '退出' }}
        </button>
      </div>
    </header>

    <main class="main">
      <PasswordView
        v-if="view === 'password'"
        :forced="forcedPassword"
        @done="handlePasswordDone"
        @cancel="handlePasswordCancel"
        @auth-error="handleAuthError"
      />

      <template v-else>
        <section class="statusbar" aria-label="面板概况">
          <div class="statusbar__summary">
            <span class="live-dot" aria-hidden="true"></span>
            <span><strong>{{ enabledCount }}</strong> / {{ gpios.length }} 个引脚已开启</span>
          </div>
          <div v-if="system" class="statusbar__system">
            <span>{{ system.model || system.hostname || 'Raspberry Pi' }}</span>
            <span class="dot-sep">·</span>
            <span class="mono">{{ system.backend }}</span>
            <span class="dot-sep">·</span>
            <span>GPIO 2–27 · BCM 编号</span>
          </div>
        </section>

        <section v-if="loading" class="skeleton-grid" aria-label="正在加载 GPIO 状态">
          <div v-for="n in 8" :key="n" class="skeleton"></div>
        </section>

        <section v-else-if="loadError" class="state-panel">
          <h2>加载 GPIO 状态失败</h2>
          <p>{{ loadError }}</p>
          <button class="btn btn--ghost" type="button" @click="loadPanel">重新加载</button>
        </section>

        <section v-else class="gpio-grid" aria-label="GPIO 引脚">
          <GPIOCard
            v-for="gpio in gpios"
            :key="gpio.pin"
            :gpio="gpio"
            :pending="Boolean(pending[gpio.pin])"
            @toggle="togglePin(gpio)"
            @edit="aliasTarget = gpio"
          />
        </section>
      </template>
    </main>

    <footer class="footer">
      <p>
        pi-panel ·
        <a href="https://github.com/LinuxSuRen/pi-panel" target="_blank" rel="noopener">
          LinuxSuRen/pi-panel
        </a>
      </p>
      <p>GPIO 输出控制 · 切换前请确认接线</p>
    </footer>
  </div>

  <AliasDialog
    v-if="aliasTarget"
    :gpio="aliasTarget"
    @close="aliasTarget = null"
    @saved="handleAliasSaved"
    @auth-error="handleAuthError"
  />
</template>
