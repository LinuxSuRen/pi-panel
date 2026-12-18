<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import {
  getMeshStatus, getXiaomiStatus, listXiaomiDevices, pollXiaomiLogin, refreshXiaomiDevices,
  setXiaomiPower, startXiaomiLogin
} from '../api'
import { notify } from '../toast'
import MeshSetupDialog from './MeshSetupDialog.vue'

const emit = defineEmits(['auth-error'])
const devices = ref([])
const status = ref(null)
const loading = ref(false)
const login = ref(null)
const loginState = ref('idle')
const loginMessage = ref('')
const pending = ref({})
const error = ref('')
const meshDialogOpen = ref(false)
const refreshing = ref(false)
const unanswered = ref([])
let pollTimer = null
let disposed = false

const starting = computed(() => loginState.value === 'starting')
const waiting = computed(() => loginState.value === 'waiting')
const keysImported = computed(() => Boolean(status.value?.keys_imported))
const meshReady = computed(() => Boolean(status.value?.mesh_ready))
const deviceCount = computed(() => Number(status.value?.devices_count || 0))
const loggedIn = computed(() => deviceCount.value > 0 || keysImported.value || meshReady.value)
const accountState = computed(() => {
  if (!loggedIn.value) return '尚未登录小米账号'
  if (meshReady.value) return '已登录，蓝牙 Mesh 已接入'
  if (keysImported.value) return '已登录，密钥已保存，首次控制时重新接入 Mesh'
  return '已登录，首次控制设备时会自动接入蓝牙 Mesh'
})

function showError(err) {
  emit('auth-error', err)
  if (err.code === 'unauthorized' || err.code === 'password_change_required') return
  error.value = err.message
  if (err.code === 'mesh_unavailable') {
    openMeshDiagnosis(err)
    return
  }
  notify(err.message, 'error')
}

// openMeshDiagnosis 只在宿主机确实缺少 Mesh 能力时打开环境检查窗口；
// 环境本身正常时（例如节点 token 冲突、设备离线）不应该把用户引到安装页。
async function openMeshDiagnosis(err) {
  try {
    const host = await getMeshStatus()
    if (host?.available) {
      notify(`${err.message}；本机 Mesh 服务正常，请查看服务端日志后重试`, 'error')
      return
    }
  } catch {
    // 状态读不到时仍然打开检查窗口，至少能显示已知原因。
  }
  meshDialogOpen.value = true
}

function openMeshDialog() {
  meshDialogOpen.value = true
}

// refreshStates 让 Mesh 设备回报自己的真实开关状态；设备不回报时保留既有值，
// 并在列表上标注「状态未确认」。
async function refreshStates({ silent = false } = {}) {
  if (refreshing.value) return
  refreshing.value = true
  try {
    const result = await refreshXiaomiDevices()
    if (disposed) return
    if (Array.isArray(result?.devices)) devices.value = result.devices
    unanswered.value = Array.isArray(result?.unanswered) ? result.unanswered : []
  } catch (err) {
    if (!silent) showError(err)
  } finally {
    refreshing.value = false
    if (!silent && !disposed) notify(unanswered.value.length ? '部分设备未回报状态' : '设备状态已读取')
  }
}

function isUnanswered(device) {
  return unanswered.value.includes(device.did)
}

function onMeshReady() {
  notify('蓝牙 Mesh 服务已就绪')
  load()
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const [list, summary] = await Promise.all([listXiaomiDevices(), getXiaomiStatus()])
    devices.value = Array.isArray(list) ? list : []
    status.value = summary || null
    if (devices.value.length) void refreshStates({ silent: true })
  } catch (err) {
    showError(err)
  } finally {
    loading.value = false
  }
}

function stopPolling() {
  if (pollTimer) {
    window.clearTimeout(pollTimer)
    pollTimer = null
  }
}

function finishLogin() {
  stopPolling()
  login.value = null
  if (loginState.value === 'waiting' || loginState.value === 'starting') loginState.value = 'idle'
}

async function startLogin() {
  if (starting.value || waiting.value) return
  stopPolling()
  login.value = null
  loginState.value = 'starting'
  loginMessage.value = ''
  error.value = ''
  try {
    const session = await startXiaomiLogin()
    if (disposed) return
    if (!session?.qr_data_uri) {
      loginState.value = 'error'
      loginMessage.value = '没有获取到二维码图片，请重新生成'
      return
    }
    login.value = session
    loginState.value = 'waiting'
    schedulePoll(session.session_id)
  } catch (err) {
    loginState.value = 'error'
    loginMessage.value = err.message
    showError(err)
  }
}

function schedulePoll(id) {
  stopPolling()
  if (disposed) return
  pollTimer = window.setTimeout(() => pollLogin(id), 2000)
}

async function pollLogin(id) {
  pollTimer = null
  if (disposed || !login.value || login.value.session_id !== id) return
  try {
    const result = await pollXiaomiLogin(id)
    if (disposed) return
    if (!result) {
      schedulePoll(id)
      return
    }
    switch (result.state) {
      case 'waiting':
        schedulePoll(id)
        return
      case 'done': {
        stopPolling()
        login.value = null
        loginState.value = 'idle'
        const count = Array.isArray(result.devices) ? result.devices.length : 0
        notify(`小米账号登录成功，已同步 ${count} 台设备`)
        await load()
        return
      }
      case 'expired':
        stopPolling()
        login.value = null
        loginState.value = 'expired'
        loginMessage.value = '二维码已过期，请重新生成'
        return
      case 'error':
        stopPolling()
        login.value = null
        loginState.value = 'error'
        loginMessage.value = result.error || '登录失败，请重新生成二维码后再试'
        notify(loginMessage.value, 'error')
        return
      default:
        schedulePoll(id)
    }
  } catch (err) {
    if (err.code === 'xiaomi_login_not_found') {
      stopPolling()
      login.value = null
      loginState.value = 'expired'
      loginMessage.value = '登录会话已失效，请重新生成二维码'
      showError(err)
      return
    }
    if (err.code === 'unauthorized' || err.code === 'password_change_required') {
      finishLogin()
      emit('auth-error', err)
      return
    }
    // Transient network errors keep the QR code alive until it expires.
    showError(err)
    schedulePoll(id)
  }
}

async function toggle(device, on) {
  if (pending.value[device.did]) return
  pending.value = { ...pending.value, [device.did]: true }
  error.value = ''
  try {
    const result = await setXiaomiPower(device.did, on)
    const power = typeof result?.power === 'boolean' ? result.power : on
    const confirmed = result?.confirmed !== false
    devices.value = devices.value.map(item =>
      item.did === device.did ? { ...item, on: power } : item
    )
    const reported = new Set(unanswered.value)
    if (confirmed) reported.delete(device.did)
    else reported.add(device.did)
    unanswered.value = [...reported]
    status.value = { ...(status.value || {}), keys_imported: true, mesh_ready: true }
    if (confirmed) {
      notify(`${device.name || device.model || '设备'}已${power ? '开启' : '关闭'}`)
    } else {
      notify(`${device.name || device.model || '设备'}已下发，但设备没有回报状态，显示为请求值`, 'error')
    }
  } catch (err) {
    showError(err)
  } finally {
    const rest = { ...pending.value }
    delete rest[device.did]
    pending.value = rest
  }
}

function unicastLabel(device) {
  if (!device.has_unicast || !device.unicast) return '未分配'
  return `0x${Number(device.unicast).toString(16).padStart(4, '0')}`
}

function formatTime(value) {
  if (!value) return ''
  const date = new Date(value)
  return Number.isNaN(date.getTime()) ? value : date.toLocaleString('zh-CN', { hour12: false })
}

onMounted(load)
onBeforeUnmount(() => {
  disposed = true
  stopPolling()
})
</script>

<template>
  <div class="sensor-page">
    <section class="panel-card">
      <div class="panel-card__head">
        <div>
          <h2>小米蓝牙</h2>
          <p class="muted">用米家 App 扫码登录，同步账号下的蓝牙 Mesh 设备，并从本机控制开关。</p>
          <p class="muted">账号状态：{{ accountState }}</p>
        </div>
        <div class="sensor-row__actions">
          <button
            class="btn btn--primary btn--sm"
            type="button"
            :disabled="starting || waiting"
            @click="startLogin"
          >
            {{ login ? '重新生成二维码' : '扫码登录小米账号' }}
          </button>
          <button class="btn btn--ghost btn--sm" type="button" :disabled="loading" @click="load">
            刷新
          </button>
        </div>
      </div>

      <p v-if="error" class="settings-hint" role="alert">{{ error }}</p>

      <div v-if="login" class="xiaomi-login">
        <img
          class="xiaomi-login__qr"
          :src="login.qr_data_uri"
          alt="小米账号登录二维码"
        />
        <div class="xiaomi-login__hint">
          <strong>请使用米家 App 扫码</strong>
          <p class="muted">扫码后在手机上确认登录，本页会自动刷新。</p>
          <p class="muted">
            二维码状态：{{ waiting ? '等待扫码确认…' : '正在生成…' }}
          </p>
          <p v-if="login.expires_at" class="muted">有效期至 {{ formatTime(login.expires_at) }}</p>
          <button class="btn btn--ghost btn--sm" type="button" @click="finishLogin">取消登录</button>
        </div>
      </div>
      <p v-else-if="loginMessage" class="settings-hint" role="status">{{ loginMessage }}</p>
      <p v-if="!login && !loggedIn" class="muted">还没有登录小米账号。</p>

      <dl class="xiaomi-status">
        <div>
          <dt>密钥状态</dt>
          <dd>{{ keysImported ? '已导入蓝牙 Mesh' : '尚未导入' }}</dd>
        </div>
        <div>
          <dt>Mesh 连接</dt>
          <dd>{{ meshReady ? '已就绪' : '未接入' }}</dd>
        </div>
        <div>
          <dt>设备数量</dt>
          <dd>{{ deviceCount }}</dd>
        </div>
      </dl>

      <div class="mesh-env">
        <div>
          <strong>蓝牙 Mesh 环境</strong>
          <p class="muted">
            开关指令通过本机 bluetooth-mesh 服务发送。遇到「Mesh 服务不可用」时，可以先检查本机是否支持 Mesh。
          </p>
        </div>
        <button class="btn btn--ghost btn--sm" type="button" @click="openMeshDialog">
          检查 Mesh 环境
        </button>
      </div>
    </section>

    <section class="panel-card">
      <div class="panel-card__head">
        <div>
          <h2>设备</h2>
          <p class="muted">开关指令通过本机 bluetooth-meshd 发送；首次控制时会自动导入 Mesh 网络。开关状态以设备回报为准。</p>
        </div>
        <div class="sensor-row__actions">
          <button
            class="btn btn--ghost btn--sm"
            type="button"
            :disabled="refreshing || !devices.length"
            @click="refreshStates()"
          >
            {{ refreshing ? '读取中…' : '读取设备状态' }}
          </button>
        </div>
      </div>
      <p v-if="loading && !devices.length" class="muted">正在读取设备…</p>
      <p v-else-if="!devices.length" class="muted">这个账号下还没有可控制的蓝牙 Mesh 设备。</p>
      <div v-else class="sensor-list">
        <article v-for="item in devices" :key="item.did" class="sensor-row">
          <div class="sensor-row__main">
            <strong>{{ item.name || item.model || item.did }}</strong>
            <div class="sensor-row__meta">
              {{ item.model || '型号未知' }}
              <template v-if="item.room"> · {{ item.room }}</template>
              <template v-if="item.mac"> · {{ item.mac }}</template>
            </div>
            <div class="sensor-row__meta">Mesh 地址：{{ unicastLabel(item) }}</div>
            <div v-if="isUnanswered(item)" class="sensor-row__meta">状态未确认：设备未回报</div>
          </div>
          <div class="sensor-row__reading">
            {{ typeof item.on === 'boolean' ? (item.on ? '已开启' : '已关闭') : '状态未知' }}
          </div>
          <div class="sensor-row__actions">
            <button
              class="switch"
              type="button"
              role="switch"
              :aria-checked="item.on ? 'true' : 'false'"
              :aria-label="`${item.on ? '关闭' : '打开'} ${item.name || item.did}`"
              :disabled="Boolean(pending[item.did]) || !item.has_unicast"
              @click="toggle(item, !item.on)"
            >
              <span class="switch__track"><span class="switch__thumb"></span></span>
              <span class="switch__text">
                {{ pending[item.did] ? '控制中' : (item.on ? '已开启' : '已关闭') }}
              </span>
            </button>
          </div>
        </article>
      </div>
    </section>

    <MeshSetupDialog
      v-if="meshDialogOpen"
      @close="meshDialogOpen = false"
      @auth-error="showError"
      @ready="onMeshReady"
    />
  </div>
</template>

<style scoped>
.xiaomi-login {
  display: flex;
  flex-wrap: wrap;
  gap: 20px;
  align-items: flex-start;
  margin: 14px 0;
}

.xiaomi-login__qr {
  width: 220px;
  height: 220px;
  padding: 10px;
  border-radius: var(--radius-sm);
  background: #fff;
  image-rendering: pixelated;
}

.xiaomi-login__hint {
  min-width: 220px;
}

.xiaomi-login__hint p {
  margin: 4px 0;
}

.xiaomi-status {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(160px, 1fr));
  gap: 10px;
  margin: 14px 0 0;
}

.xiaomi-status div {
  padding: 10px 12px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-panel-2);
}

.xiaomi-status dt {
  color: var(--color-text-3);
  font-size: 12px;
}

.xiaomi-status dd {
  margin: 4px 0 0;
  font-weight: 600;
}

.mesh-env {
  display: flex;
  flex-wrap: wrap;
  gap: 12px;
  align-items: center;
  justify-content: space-between;
  margin-top: 14px;
  padding: 12px 14px;
  border: 1px dashed var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-panel-2);
}

.mesh-env p {
  margin: 4px 0 0;
  font-size: 13px;
}
</style>
