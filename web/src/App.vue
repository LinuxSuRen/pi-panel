<script setup>
import { computed, nextTick, onMounted, onUnmounted, ref, watch } from 'vue'
import {
  getDashboard,
  getBluetoothStatus,
  setBluetoothPower,
  getGPIOs,
  getMe,
  getMetrics,
  getSSO,
  getSensors,
  getSystem,
  logout,
  setLevel,
  temporaryOn
} from './api'
import { notify } from './toast'
import LoginView from './components/LoginView.vue'
import PasswordView from './components/PasswordView.vue'
import DashboardView from './components/DashboardView.vue'
import GPIOCard from './components/GPIOCard.vue'
import SensorView from './components/SensorView.vue'
import BoardView from './components/BoardView.vue'
import PinSettingsDialog from './components/PinSettingsDialog.vue'
import TaskView from './components/TaskView.vue'
import SystemSettingsView from './components/SystemSettingsView.vue'
import ToastStack from './components/ToastStack.vue'
import BluetoothView from './components/BluetoothView.vue'
import XiaomiView from './components/XiaomiView.vue'

const PIN_TAB_KEY = 'pi-panel.pin-tab'
const VIEW_KEY = 'pi-panel.view'
const VIEW_KEYS = ['dashboard', 'gpio', 'sensors', 'bluetooth', 'xiaomi', 'board', 'tasks', 'settings']
const SSO_ATTEMPT_KEY = 'pi-panel.sso-attempt'
const SSO_RETRY_WINDOW = 30 * 1000

const booting = ref(true)
const bootError = ref('')
const me = ref(null)
const system = ref(null)
const metrics = ref(null)
const gpios = ref([])
const sensors = ref({})
const bluetoothSwitches = ref([])
const bluetoothPending = ref({})
const loading = ref(false)
const loadError = ref('')
const view = ref(readView())
const forcedPassword = ref(false)
const pinTab = ref(readPinTab())
const aliasTarget = ref(null)
const pending = ref({})
const loggingOut = ref(false)
const streamLive = ref(false)
const lastSnapshotAt = ref(null)
let dashboardStream = null
let streamFallback = null

const aliasedGPIOs = computed(() => gpios.value.filter(gpio => Boolean(gpio.alias)))
const visibleGPIOs = computed(() =>
  pinTab.value === 'aliased' ? aliasedGPIOs.value : gpios.value
)
const tabs = computed(() => [
  { key: 'aliased', label: '已命名', count: aliasedGPIOs.value.length },
  { key: 'all', label: '全部引脚', count: gpios.value.length }
])
const navItems = [
  { key: 'dashboard', label: '首页' },
  { key: 'gpio', label: 'GPIO 管理' },
  { key: 'sensors', label: '传感器' },
  { key: 'bluetooth', label: '蓝牙设备' },
  { key: 'xiaomi', label: '小米蓝牙' },
  { key: 'board', label: 'GPIO 布局' },
  { key: 'tasks', label: '定时任务' },
  { key: 'settings', label: '系统设置' }
]
watch(view, selected => {
  if (!VIEW_KEYS.includes(selected)) return
  try {
    localStorage.setItem(VIEW_KEY, selected)
  } catch {
    // Keep navigation working when browser storage is unavailable.
  }
}, { flush: 'sync' })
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

function readView() {
  try {
    const saved = localStorage.getItem(VIEW_KEY)
    return VIEW_KEYS.includes(saved) ? saved : 'dashboard'
  } catch {
    return 'dashboard'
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
  view.value = 'gpio'
  selectPinTab('all')
  await nextTick()
  const card = document.querySelector(`[data-gpio-pin="${pin}"]`)
  if (card) card.scrollIntoView({ behavior: 'smooth', block: 'center' })
}

onMounted(boot)
onUnmounted(stopStream)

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
    startStream()
  } catch (error) {
    if (error.code === 'unauthorized') {
      me.value = null
      view.value = 'dashboard'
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
    const [info, list, sensorPayload, usage] = await Promise.all([
      getSystem(),
      getGPIOs(),
      getSensors(),
      getMetrics()
    ])
    system.value = info
    gpios.value = Array.isArray(list) ? list : []
    sensors.value = sensorPayload || {}
    metrics.value = usage || null
    const dashboard = await getDashboard()
    bluetoothSwitches.value = dashboard?.bluetooth_switches || []
  } catch (error) {
    if (!handleAuthError(error)) loadError.value = error.message
  } finally {
    loading.value = false
  }
}

function applySnapshot(snapshot) {
  if (!snapshot || typeof snapshot !== 'object') return
  if (snapshot.system && typeof snapshot.system === 'object') system.value = snapshot.system
  if (Array.isArray(snapshot.gpios)) gpios.value = snapshot.gpios
  if (snapshot.sensors && typeof snapshot.sensors === 'object') sensors.value = snapshot.sensors
  if (Array.isArray(snapshot.bluetooth_switches)) bluetoothSwitches.value = snapshot.bluetooth_switches
  if (snapshot.metrics && typeof snapshot.metrics === 'object') metrics.value = snapshot.metrics
  lastSnapshotAt.value = snapshot.at || new Date().toISOString()
}

async function updateBluetoothSwitch(device, on) {
  if (bluetoothPending.value[device.id]) return
  bluetoothPending.value = { ...bluetoothPending.value, [device.id]: true }
  try {
    const result = on === undefined
      ? await getBluetoothStatus(device.id)
      : await setBluetoothPower(device.id, on)
    bluetoothSwitches.value = bluetoothSwitches.value.map(item =>
      item.id === device.id ? { ...item, on: result.power, observed_at: new Date().toISOString(), error: '' } : item
    )
  } catch (error) {
    bluetoothSwitches.value = bluetoothSwitches.value.map(item =>
      item.id === device.id ? { ...item, on: null, error: '读取或控制失败' } : item
    )
    if (!handleAuthError(error)) notify(error.message, 'error')
  } finally {
    const next = { ...bluetoothPending.value }
    delete next[device.id]
    bluetoothPending.value = next
  }
}

function startStream() {
  if (!me.value || forcedPassword.value || dashboardStream || streamFallback) return

  // Browsers without EventSource fall back to polling the same snapshot.
  if (typeof EventSource === 'undefined') {
    streamFallback = window.setInterval(async () => {
      try {
        applySnapshot(await getDashboard())
        streamLive.value = true
      } catch (error) {
        if (!handleAuthError(error)) streamLive.value = false
      }
    }, 2000)
    return
  }

  dashboardStream = new EventSource('/api/dashboard/stream')
  dashboardStream.addEventListener('snapshot', event => {
    try {
      const payload = JSON.parse(event.data)
      applySnapshot(payload && payload.data)
      streamLive.value = true
    } catch {
      // Ignore a malformed event; the next snapshot will replace the state.
    }
  })
  dashboardStream.onerror = () => {
    // EventSource reconnects automatically; only stop when the session is gone.
    getMe().catch(error => {
      if (!handleAuthError(error)) stopStream()
    })
  }
}

function stopStream() {
  if (dashboardStream) {
    dashboardStream.close()
    dashboardStream = null
  }
  if (streamFallback) {
    window.clearInterval(streamFallback)
    streamFallback = null
  }
  streamLive.value = false
}

function handleAuthError(error) {
  stopStream()
  if (error.code === 'unauthorized') {
    me.value = null
    view.value = 'dashboard'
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
  view.value = 'dashboard'
  await loadPanel()
  startStream()
}

function handlePasswordDone(user) {
  me.value = user
  forcedPassword.value = false
  view.value = 'dashboard'
  loadPanel()
  startStream()
}

function handlePasswordCancel() {
  if (!forcedPassword.value) view.value = 'dashboard'
}

function openPassword() {
  forcedPassword.value = false
  view.value = 'password'
}

async function handleLogout() {
  stopStream()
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
    metrics.value = null
    gpios.value = []
    sensors.value = {}
    lastSnapshotAt.value = null
    aliasTarget.value = null
    forcedPassword.value = false
    view.value = 'dashboard'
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
          <small>树莓派设备管理面板</small>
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
        <template v-for="item in navItems" :key="item.key">
          <button
            v-if="view !== 'password'"
            class="btn btn--ghost"
            :class="{ 'nav-item--active': view === item.key }"
            type="button"
            :aria-current="view === item.key ? 'page' : undefined"
            @click="view = item.key"
          >
            {{ item.label }}
          </button>
        </template>
        <button
          v-if="view !== 'password'"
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

      <DashboardView
        v-else-if="view === 'dashboard'"
        :system="system"
        :metrics="metrics"
        :gpios="gpios"
        :sensors="sensors"
        :bluetooth-switches="bluetoothSwitches"
        :bluetooth-pending="bluetoothPending"
        :live="streamLive"
        :last-update="lastSnapshotAt"
        @toggle="togglePin"
        @bluetooth-update="updateBluetoothSwitch"
        @navigate="view = $event"
      />

      <SensorView
        v-else-if="view === 'sensors'"
        :payload="sensors"
        :gpios="gpios"
        @auth-error="handleAuthError"
        @reload="loadPanel"
      />

      <BluetoothView
        v-else-if="view === 'bluetooth'"
        @auth-error="handleAuthError"
      />

      <XiaomiView
        v-else-if="view === 'xiaomi'"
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
        :audio="(system && system.audio) || {}"
        :gpios="gpios"
        @select="focusPin"
      />

      <template v-else-if="view === 'gpio'">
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
      <p>设备概览 · 传感器读数 · 系统监控 · GPIO 与自动化</p>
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
