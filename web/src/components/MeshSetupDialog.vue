<script setup>
import { computed, onBeforeUnmount, onMounted, ref } from 'vue'
import { getMeshStatus, startMeshSetup } from '../api'

const emit = defineEmits(['close', 'auth-error', 'ready'])

const dialog = ref(null)
const status = ref(null)
const setup = ref({ state: 'idle' })
const loading = ref(false)
const error = ref('')
const confirming = ref(false)
const copied = ref(false)
let pollTimer = null
let disposed = false

const available = computed(() => Boolean(status.value?.available))
const installable = computed(() => {
  const value = status.value
  if (!value || value.available || !value.privileged) return false
  return Boolean(value.meshd_installed || value.install_supported)
})
const running = computed(() => setup.value.state === 'running')
const adapterLabel = computed(() => {
  const adapters = status.value?.adapters || []
  return adapters.length ? adapters.map(adapter => adapter.name).join('、') : '未检测到'
})
const verdict = computed(() => {
  if (!status.value) return { tone: 'muted', title: '正在检查本机蓝牙 Mesh 环境…', detail: '' }
  if (status.value.available) {
    return { tone: 'ok', title: '本机可以使用蓝牙 Mesh', detail: status.value.detail }
  }
  if (status.value.supported) {
    return { tone: 'warn', title: '本机硬件支持，蓝牙 Mesh 服务尚未就绪', detail: status.value.detail }
  }
  return { tone: 'bad', title: '本机暂时无法使用蓝牙 Mesh', detail: status.value.detail }
})
const checks = computed(() => {
  const value = status.value
  if (!value) return []
  const items = [
    { label: '操作系统', value: value.platform === 'linux' ? 'Linux' : value.platform, ok: value.platform === 'linux' },
    { label: '蓝牙适配器', value: adapterLabel.value, ok: (value.adapters || []).length > 0 },
    { label: 'bluetooth-meshd', value: value.meshd_installed ? '已安装' : '未安装', ok: value.meshd_installed },
    { label: 'bluetooth-mesh.service', value: value.service_unit_installed ? '已安装' : '缺失', ok: value.service_unit_installed }
  ]
  if (value.platform === 'linux') {
    items.push({
      label: '内核 AF_ALG AEAD',
      value: value.crypto_available ? '可用' : (value.crypto_blocked_files || []).length ? '被配置禁用' : '不可用',
      ok: Boolean(value.crypto_available)
    })
  }
  items.push(
    { label: 'Mesh 服务状态', value: value.service_active ? '运行中' : '未运行', ok: value.service_active },
    { label: '面板权限', value: value.privileged ? 'root，可以自动修复' : '非 root，需要手动执行命令', ok: value.privileged }
  )
  return items
})

function stopPolling() {
  if (pollTimer) {
    window.clearTimeout(pollTimer)
    pollTimer = null
  }
}

function handleError(err) {
  if (err.code === 'unauthorized' || err.code === 'password_change_required') {
    emit('auth-error', err)
    return
  }
  error.value = err.message
}

async function load() {
  loading.value = true
  error.value = ''
  try {
    const payload = await getMeshStatus()
    if (disposed) return
    status.value = payload
    setup.value = payload?.setup || { state: 'idle' }
    if (setup.value.state === 'running') schedulePoll()
  } catch (err) {
    handleError(err)
  } finally {
    loading.value = false
  }
}

function schedulePoll() {
  stopPolling()
  if (disposed) return
  pollTimer = window.setTimeout(pollSetup, 2000)
}

async function pollSetup() {
  pollTimer = null
  if (disposed) return
  try {
    const payload = await getMeshStatus()
    if (disposed) return
    status.value = payload
    setup.value = payload?.setup || { state: 'idle' }
    if (setup.value.state === 'running') {
      schedulePoll()
      return
    }
    if (setup.value.state === 'succeeded') emit('ready')
  } catch (err) {
    handleError(err)
    schedulePoll()
  }
}

async function install() {
  if (!confirming.value) {
    confirming.value = true
    return
  }
  confirming.value = false
  error.value = ''
  try {
    const payload = await startMeshSetup()
    if (disposed) return
    status.value = payload
    setup.value = payload?.setup || { state: 'running' }
    schedulePoll()
  } catch (err) {
    if (err.code === 'mesh_setup_requires_root') {
      // 权限不足时后端会拒绝；刷新一次状态，展示可复制的命令。
      confirming.value = false
      await load()
      return
    }
    handleError(err)
  }
}

function copyCommands() {
  const commands = (status.value?.commands || []).join('\n')
  if (!commands) return
  if (!navigator.clipboard) {
    error.value = '当前浏览器不支持一键复制，请手动选择命令复制'
    return
  }
  navigator.clipboard.writeText(commands).then(() => {
    copied.value = true
    window.setTimeout(() => {
      copied.value = false
    }, 2000)
  }).catch(() => {
    error.value = '复制失败，请手动选择命令复制'
  })
}

function close() {
  if (dialog.value) dialog.value.close()
}

function onBackdrop(event) {
  if (event.target === dialog.value) close()
}

onMounted(() => {
  if (dialog.value) dialog.value.showModal()
  load()
})

onBeforeUnmount(() => {
  disposed = true
  stopPolling()
})
</script>

<template>
  <dialog ref="dialog" class="modal modal--wide" @close="emit('close')" @click="onBackdrop">
    <div class="modal__panel">
      <header class="modal__head">
        <h2>蓝牙 Mesh 环境检查</h2>
        <p>小米 Mesh 设备通过本机的 bluetooth-mesh 服务控制；这里检查本机是否具备条件，并给出修复办法。</p>
      </header>

      <div class="mesh-verdict" :class="`mesh-verdict--${verdict.tone}`" role="status">
        <strong>{{ verdict.title }}</strong>
        <p v-if="verdict.detail">{{ verdict.detail }}</p>
      </div>

      <ul class="mesh-checks">
        <li
          v-for="item in checks"
          :key="item.label"
          class="mesh-checks__item"
          :class="{ 'mesh-checks__item--bad': !item.ok }"
        >
          <span class="mesh-checks__label">{{ item.label }}</span>
          <span class="mesh-checks__value">{{ item.value }}</span>
        </li>
      </ul>

      <div v-if="(status?.commands || []).length" class="mesh-commands">
        <div class="mesh-commands__head">
          <strong>手动修复命令</strong>
          <button class="btn btn--ghost btn--sm" type="button" @click="copyCommands">
            {{ copied ? '已复制' : '复制命令' }}
          </button>
        </div>
        <pre class="mesh-commands__code">{{ (status?.commands || []).join('\n') }}</pre>
      </div>

      <ul v-if="(status?.notes || []).length" class="mesh-notes">
        <li v-for="note in status.notes" :key="note">{{ note }}</li>
      </ul>

      <p v-if="running" class="settings-hint" role="status">
        正在安装并启动蓝牙 Mesh 服务，完成后会自动刷新本页…
      </p>
      <p
        v-else-if="setup.state === 'failed' && setup.message"
        class="settings-hint"
        role="alert"
      >
        {{ setup.message }}
      </p>
      <p
        v-else-if="setup.state === 'succeeded'"
        class="settings-hint"
        role="status"
      >
        蓝牙 Mesh 服务已就绪，可以重新控制小米 Mesh 设备了。
      </p>
      <p v-if="error" class="form-error" role="alert">{{ error }}</p>

      <footer class="modal__foot">
        <span class="spacer"></span>
        <button class="btn btn--ghost" type="button" :disabled="loading || running" @click="load">
          重新检测
        </button>
        <button
          v-if="installable && !available"
          class="btn btn--primary"
          type="button"
          :disabled="running || loading"
          @click="install"
        >
          {{ confirming ? '确认安装到本机' : '自动安装并启用' }}
        </button>
        <button class="btn btn--ghost" type="button" @click="close">关闭</button>
      </footer>
      <p v-if="installable && confirming" class="muted mesh-confirm">
        将执行上方命令，并需要面板以 root 运行；安装过程中请勿关闭页面。
      </p>
    </div>
  </dialog>
</template>

<style scoped>
.mesh-verdict {
  margin: 12px 0;
  padding: 12px 14px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-panel-2);
}

.mesh-verdict p {
  margin: 6px 0 0;
  font-size: 13px;
  color: var(--color-text-2);
}

.mesh-verdict--ok {
  border-color: var(--color-ok, #2f7d32);
}

.mesh-verdict--warn {
  border-color: var(--color-warn, #b26a00);
}

.mesh-verdict--bad {
  border-color: var(--color-danger, #b3261e);
}

.mesh-checks {
  display: grid;
  grid-template-columns: repeat(auto-fit, minmax(200px, 1fr));
  gap: 8px;
  margin: 0 0 12px;
  padding: 0;
  list-style: none;
}

.mesh-checks__item {
  display: flex;
  flex-direction: column;
  gap: 2px;
  padding: 8px 10px;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-panel-2);
}

.mesh-checks__item--bad {
  border-color: var(--color-danger, #b3261e);
}

.mesh-checks__label {
  font-size: 12px;
  color: var(--color-text-3);
}

.mesh-checks__value {
  font-weight: 600;
}

.mesh-commands {
  margin: 0 0 12px;
}

.mesh-commands__head {
  display: flex;
  align-items: center;
  justify-content: space-between;
  gap: 8px;
  margin-bottom: 6px;
}

.mesh-commands__code {
  margin: 0;
  padding: 10px 12px;
  overflow-x: auto;
  border: 1px solid var(--color-border);
  border-radius: var(--radius-sm);
  background: var(--color-panel-2);
  font-size: 13px;
  white-space: pre-wrap;
  word-break: break-all;
}

.mesh-notes {
  margin: 0;
  padding-left: 18px;
  font-size: 13px;
}

.mesh-confirm {
  margin: 8px 0 0;
  font-size: 13px;
}
</style>
