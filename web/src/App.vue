<script setup>
import { computed, nextTick, onMounted, ref } from 'vue'
import {
  getGPIOs,
  getMe,
  getSSO,
  getSystem,
  logout,
  setLevel,
  temporaryOn
} from './api'
import { notify } from './toast'
import LoginView from './components/LoginView.vue'
import PasswordView from './components/PasswordView.vue'
import GPIOCard from './components/GPIOCard.vue'
import BoardView from './components/BoardView.vue'
import PinSettingsDialog from './components/PinSettingsDialog.vue'
import TaskView from './components/TaskView.vue'
import SystemSettingsView from './components/SystemSettingsView.vue'
import ToastStack from './components/ToastStack.vue'

const PIN_TAB_KEY = 'pi-panel.pin-tab'
const SSO_ATTEMPT_KEY = 'pi-panel.sso-attempt'
const SSO_RETRY_WINDOW = 30 * 1000

const booting = ref(true)
const bootError = ref('')
const me = ref(null)
const system = ref(null)
const gpios = ref([])
const loading = ref(false)
const loadError = ref('')
const view = ref('panel')
const forcedPassword = ref(false)
const pinTab = ref(readPinTab())
const aliasTarget = ref(null)
const pending = ref({})
const loggingOut = ref(false)

const aliasedGPIOs = computed(() => gpios.value.filter(gpio => Boolean(gpio.alias)))
const visibleGPIOs = computed(() =>
  pinTab.value === 'aliased' ? aliasedGPIOs.value : gpios.value
)
const tabs = computed(() => [
  { key: 'aliased', label: '已命名', count: aliasedGPIOs.value.length },
  { key: 'all', label: '全部引脚', count: gpios.value.length }
])
const enabledCount = computed(() => gpios.value.filter(isDeviceOn).length)
const modelLabel = computed(() => {
  const info = system.value
  return (info && info.board && info.board.model) || (info && info.model) ||
    (info && info.hostname) || 'Raspberry Pi'
})
const temperature = computed(() => (system.value && system.value.temperature) || null)
const temperatureLabel = computed(() => {
  const value = temperature.value && temperature.value.celsius
  if (typeof value !== 'number' || !Number.isFinite(value)) return ''
  return `${value.toFixed(1)}°C`
})
const temperatureTitle = computed(() => {
  const source = temperature.value && temperature.value.source
  return source ? `SoC 温度（${source}）` : 'SoC 温度'
})
const gpioRange = computed(() => {
  if (!gpios.value.length) return 'BCM 编号'
  const values = gpios.value.map(gpio => gpio.pin)
  return `GPIO ${Math.min(...values)}–${Math.max(...values)} · BCM 编号`
})
const versionLabel = computed(() => {
  const version = system.value && system.value.version
  if (!version || version === 'dev') return 'dev'
  return version.startsWith('v') ? version : `v${version}`
})

function isDeviceOn(gpio) {
  return gpio.inverted ? gpio.level === 0 : gpio.level === 1
}

function readPinTab() {
  try {
    const saved = localStorage.getItem(PIN_TAB_KEY)
    return saved === 'aliased' || saved === 'all' ? saved : 'aliased'
  } catch {
    return 'aliased'
  }
}

function selectPinTab(tab) {
  pinTab.value = tab
  try {
    localStorage.setItem(PIN_TAB_KEY, tab)
  } catch {
    // 浏览器禁用本地存储时仍可临时切换
  }
}

async function focusPin(pin) {
  view.value = 'panel'
  selectPinTab('all')
  await nextTick()
  const card = document.querySelector(`[data-gpio-pin="${pin}"]`)
  if (card) card.scrollIntoView({ behavior: 'smooth', block: 'center' })
}

onMounted(boot)

async function boot() {
  booting.value = true
  bootError.value = ''
  consumeSSOResult()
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
      tryAutoSSO()
    } else {
      bootError.value = error.message
    }
  } finally {
    booting.value = false
  }
}

function consumeSSOResult() {
  const result = new URLSearchParams(window.location.search).get('sso')
  if (!result) return
  window.history.replaceState(null, '', window.location.pathname + window.location.hash)
  if (result === 'error') notify('单点登录失败，请使用本地密码登录或重试', 'error')
}

async function tryAutoSSO() {
  try {
    const info = await getSSO()
    if (!info || !info.enabled || info.auto_login === false) return
    const last = Number(sessionStorage.getItem(SSO_ATTEMPT_KEY) || 0)
    if (Date.now() - last < SSO_RETRY_WINDOW) return
    sessionStorage.setItem(SSO_ATTEMPT_KEY, String(Date.now()))
    // prompt=none 会在门户已有会话时静默授权，否则回调返回 login_required。
    window.location.replace('/oauth/login?prompt=none')
  } catch {
    // 探测失败时保留本地登录入口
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
  if (system.value && system.value.sso_enabled) {
    // 顶层跳转让门户也能清除会话，下次 SSO 登录不会自动回跳。
    window.location.assign('/oauth/logout')
    return
  }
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
  const turningOn = !isDeviceOn(gpio)
  // 反相时「开」对应低电平，写入服务端的始终是物理电平。
  const next = gpio.inverted ? (turningOn ? 0 : 1) : (turningOn ? 1 : 0)
  pending.value = { ...pending.value, [gpio.pin]: true }
  try {
    const updated = await setLevel(gpio.pin, next)
    replacePin(updated)
    const name = updated.alias || `GPIO ${updated.pin}`
    notify(`${name} 已${isDeviceOn(updated) ? '开启' : '关闭'}`)
  } catch (error) {
    if (!handleAuthError(error)) notify(error.message, 'error')
  } finally {
    const rest = { ...pending.value }
    delete rest[gpio.pin]
    pending.value = rest
  }
}

async function temporarySwitch(gpio, minutes) {
  if (pending.value[gpio.pin]) return
  pending.value = { ...pending.value, [gpio.pin]: true }
  try {
    const updated = await temporaryOn(gpio.pin, minutes)
    replacePin(updated)
    const name = updated.alias || `GPIO ${updated.pin}`
    notify(`${name} 临时开启，${minutes} 分钟后自动关闭`)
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

function handlePinSaved(updated) {
  const previous = aliasTarget.value
  replacePin(updated)
  aliasTarget.value = null
  const messages = []
  if (previous && updated.alias !== previous.alias) {
    messages.push(updated.alias ? `别名已保存为「${updated.alias}」` : '已清除别名')
  }
  if (previous && Boolean(updated.inverted) !== Boolean(previous.inverted)) {
    messages.push(updated.inverted ? '已改为低电平开启' : '已改为高电平开启')
  }
  if (messages.length) notify(messages.join('，'))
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
        <span class="chip" :title="modelLabel">{{ modelLabel }}</span>
        <span v-if="temperatureLabel" class="chip chip--temp" :title="temperatureTitle">
          {{ temperatureLabel }}
        </span>
        <span class="chip chip--mono">{{ versionLabel }}</span>
      </div>

      <div class="topbar__actions">
        <button
          v-if="view !== 'password'"
          class="btn btn--ghost"
          type="button"
          @click="view = view === 'board' ? 'panel' : 'board'"
        >
          {{ view === 'board' ? '返回面板' : 'GPIO 布局' }}
        </button>
        <button
          v-if="view !== 'password'"
          class="btn btn--ghost"
          type="button"
          @click="view = view === 'tasks' ? 'panel' : 'tasks'"
        >
          {{ view === 'tasks' ? '返回面板' : '定时任务' }}
        </button>
        <button
          v-if="view !== 'password'"
          class="btn btn--ghost"
          type="button"
          @click="view = view === 'settings' ? 'panel' : 'settings'"
        >
          {{ view === 'settings' ? '返回面板' : '系统设置' }}
        </button>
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

      <TaskView
        v-else-if="view === 'tasks'"
        :gpios="gpios"
        @auth-error="handleAuthError"
      />

      <SystemSettingsView
        v-else-if="view === 'settings'"
        :temperature="temperature"
        @auth-error="handleAuthError"
      />

      <BoardView
        v-else-if="view === 'board'"
        :board="(system && system.board) || {}"
        :temperature="temperature"
        :buses="(system && system.buses) || {}"
        :gpios="gpios"
        @select="focusPin"
      />

      <template v-else>
        <section class="statusbar" aria-label="面板概况">
          <div class="statusbar__summary">
            <span class="live-dot" aria-hidden="true"></span>
            <span><strong>{{ enabledCount }}</strong> / {{ gpios.length }} 个引脚已开启</span>
          </div>
          <div v-if="system" class="statusbar__system">
            <span>{{ modelLabel }}</span>
            <span class="dot-sep">·</span>
            <span class="mono">{{ system.backend }}</span>
            <span class="dot-sep">·</span>
            <span>{{ gpioRange }}</span>
            <template v-if="temperatureLabel">
              <span class="dot-sep">·</span>
              <span class="statusbar__temperature" :title="temperatureTitle">{{ temperatureLabel }}</span>
            </template>
          </div>
        </section>

        <div class="tabs" role="tablist" aria-label="引脚分组">
          <button
            v-for="tab in tabs"
            :key="tab.key"
            class="tab"
            :class="{ 'tab--active': pinTab === tab.key }"
            type="button"
            role="tab"
            :aria-selected="pinTab === tab.key ? 'true' : 'false'"
            @click="selectPinTab(tab.key)"
          >
            {{ tab.label }} <span class="tab__count">{{ tab.count }}</span>
          </button>
        </div>

        <section v-if="loading" class="skeleton-grid" aria-label="正在加载 GPIO 状态">
          <div v-for="n in 8" :key="n" class="skeleton"></div>
        </section>

        <section v-else-if="loadError" class="state-panel">
          <h2>加载 GPIO 状态失败</h2>
          <p>{{ loadError }}</p>
          <button class="btn btn--ghost" type="button" @click="loadPanel">重新加载</button>
        </section>

        <section v-else-if="pinTab === 'aliased' && !visibleGPIOs.length" class="state-panel">
          <h2>还没有已命名的引脚</h2>
          <p>给引脚设置别名后，它们会出现在这个分组里。</p>
          <button class="btn btn--ghost" type="button" @click="selectPinTab('all')">查看全部引脚</button>
        </section>

        <section v-else class="gpio-grid" aria-label="GPIO 引脚">
          <GPIOCard
            v-for="gpio in visibleGPIOs"
            :key="gpio.pin"
            :gpio="gpio"
            :pending="Boolean(pending[gpio.pin])"
            @toggle="togglePin(gpio)"
            @temporary="minutes => temporarySwitch(gpio, minutes)"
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

  <PinSettingsDialog
    v-if="aliasTarget"
    :gpio="aliasTarget"
    @close="aliasTarget = null"
    @saved="handlePinSaved"
    @auth-error="handleAuthError"
  />
</template>
