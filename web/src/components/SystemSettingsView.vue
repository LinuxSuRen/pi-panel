<script setup>
import { computed, nextTick, onMounted, reactive, ref } from 'vue'
import { cancelPendingSwitch, confirmPendingSwitch, getMCPToken, getSettings, listPendingSwitches, updateMCP, updateSSO, updateSwitches, updateThermalProtection } from '../api'
import { notify } from '../toast'

const props = defineProps({
  temperature: { type: Object, default: null }
})
const emit = defineEmits(['auth-error'])

const defaults = {
  enabled: true,
  shutdown_celsius: 85,
  resume_celsius: 75,
  sample_seconds: 10,
  sustained_readings: 3,
  cooldown_minutes: 10
}

const loading = ref(true)
const saving = ref(false)
const savingMCP = ref(false)
const copyingMCP = ref(false)
const mcp = ref(null)
const switchConfirm = ref(false)
const savingSwitchConfirm = ref(false)
const pendingSwitches = ref([])
const manualMCPConfig = ref('')
const manualMCPInput = ref(null)
const loadError = ref('')
const formError = ref('')
const settings = ref(null)
const status = ref({})
const form = reactive({ ...defaults })
const sso = reactive({
  enabled: false,
  issuer: '',
  client_id: '',
  client_secret: '',
  redirect_url: '',
  allowed_groups: '',
  dial_address: ''
})
const clientSecretSet = ref(false)
const savingSSO = ref(false)
const ssoError = ref('')

const currentCelsius = computed(() => {
  const value = props.temperature && props.temperature.celsius
  return typeof value === 'number' && Number.isFinite(value) ? value : null
})

const currentTemperatureLabel = computed(() =>
  currentCelsius.value === null ? '未检测到温度传感器' : `${currentCelsius.value.toFixed(1)}°C`
)

const temperatureState = computed(() => {
  if (status.value.triggered) return { label: '保护已触发', tone: 'danger' }
  if (currentCelsius.value === null) return { label: '无传感器', tone: 'off' }
  if (currentCelsius.value >= form.shutdown_celsius) return { label: '达到关机温度', tone: 'danger' }
  if (currentCelsius.value >= form.shutdown_celsius - 5) return { label: '接近阈值', tone: 'warning' }
  return { label: '温度正常', tone: 'on' }
})

const lastTriggeredLabel = computed(() => {
  const value = settings.value && settings.value.last_triggered_at
  if (!value) return '尚未触发'
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString('zh-CN', { hour12: false })
})

function handleError(error) {
  emit('auth-error', error)
  if (error.code === 'unauthorized' || error.code === 'password_change_required') return true
  notify(error.message, 'error')
  return false
}

function apply(value) {
  settings.value = value
  form.enabled = Boolean(value.enabled)
  form.shutdown_celsius = value.shutdown_celsius
  form.resume_celsius = value.resume_celsius
  form.sample_seconds = value.sample_seconds
  form.sustained_readings = value.sustained_readings
  form.cooldown_minutes = value.cooldown_minutes
}

function applySSO(value) {
  sso.enabled = Boolean(value.enabled)
  sso.issuer = value.issuer || ''
  sso.client_id = value.client_id || ''
  sso.client_secret = ''
  sso.redirect_url = value.redirect_url || ''
  sso.allowed_groups = value.allowed_groups || ''
  sso.dial_address = value.dial_address || ''
  clientSecretSet.value = Boolean(value.client_secret_set)
}

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const payload = await getSettings()
    apply(payload.thermal || defaults)
    status.value = payload.status || {}
    mcp.value = payload.mcp
    switchConfirm.value = Boolean(payload.switches && payload.switches.require_confirm)
    applySSO(payload.sso || {})
    await refreshPendingSwitches()
  } catch (error) {
    if (!handleError(error)) loadError.value = error.message
  } finally {
    loading.value = false
  }
}

onMounted(load)

async function toggleSwitchConfirm() {
  if (savingSwitchConfirm.value) return
  savingSwitchConfirm.value = true
  try {
    const payload = await updateSwitches({ require_confirm: !switchConfirm.value })
    switchConfirm.value = Boolean(payload.switches && payload.switches.require_confirm)
    await refreshPendingSwitches()
    notify(switchConfirm.value ? '开关操作需二次确认已开启' : '开关操作需二次确认已关闭')
  } catch (err) {
    notify(errorMessage(err), 'error')
  } finally {
    savingSwitchConfirm.value = false
  }
}

async function refreshPendingSwitches() {
  try {
    pendingSwitches.value = await listPendingSwitches()
  } catch (err) {
    notify(errorMessage(err), 'error')
  }
}

async function confirmSwitch(item) {
  try {
    pendingSwitches.value = await confirmPendingSwitch(item.id)
    notify(`已执行：${item.name || item.target} ${item.on ? '开启' : '关闭'}`)
  } catch (err) {
    notify(errorMessage(err), 'error')
  }
}

async function cancelSwitch(item) {
  try {
    pendingSwitches.value = await cancelPendingSwitch(item.id)
    notify('已取消待确认操作')
  } catch (err) {
    notify(errorMessage(err), 'error')
  }
}

async function toggleMCP() {
  if (savingMCP.value || !mcp.value.available) return
  savingMCP.value = true
  try {
    mcp.value = await updateMCP(!mcp.value.enabled)
    notify(mcp.value.enabled ? 'MCP 服务已启用' : 'MCP 服务已关闭')
  } catch (error) {
    handleError(error)
  } finally {
    savingMCP.value = false
  }
}

async function copyMCPConfig() {
  if (copyingMCP.value || !mcp.value.available) return
  copyingMCP.value = true
  manualMCPConfig.value = ''
  try {
    const { token } = await getMCPToken()
    const config = JSON.stringify({
      mcpServers: {
        'pi-panel': {
          type: 'http',
          url: new URL('/mcp', window.location.origin).href,
          headers: { Authorization: `Bearer ${token}` }
        }
      }
    }, null, 2)

    if (navigator.clipboard && window.isSecureContext) {
      try {
        await navigator.clipboard.writeText(config)
        notify('MCP 配置已复制，请妥善保管令牌')
        return
      } catch {
        // Fall back to a selectable field when clipboard permission is denied.
      }
    }
    manualMCPConfig.value = config
    await nextTick()
    manualMCPInput.value.select()
    let copied = false
    try {
      copied = document.execCommand('copy')
    } catch {
      // Keep the selected text available for manual copying.
    }
    if (copied) {
      manualMCPConfig.value = ''
      notify('MCP 配置已复制，请妥善保管令牌')
    } else {
      notify('无法自动复制，请手动复制已选中的配置', 'error')
    }
  } catch (error) {
    handleError(error)
  } finally {
    copyingMCP.value = false
  }
}

function fillDefaults() {
  Object.assign(form, defaults)
  formError.value = ''
}

function validate() {
  const shutdown = Number(form.shutdown_celsius)
  const resume = Number(form.resume_celsius)
  if (!Number.isFinite(shutdown) || shutdown < 60 || shutdown > 110) {
    return '关机温度需在 60–110°C 之间'
  }
  if (!Number.isFinite(resume) || resume < 30 || resume > shutdown - 2) {
    return '解除温度需至少低于关机温度 2°C'
  }
  if (!Number.isInteger(form.sample_seconds) || form.sample_seconds < 1 || form.sample_seconds > 60) {
    return '检测间隔需在 1–60 秒之间'
  }
  if (!Number.isInteger(form.sustained_readings) || form.sustained_readings < 1 || form.sustained_readings > 30) {
    return '连续次数需在 1–30 次之间'
  }
  if (!Number.isInteger(form.cooldown_minutes) || form.cooldown_minutes < 0 || form.cooldown_minutes > 1440) {
    return '重试间隔需在 0–1440 分钟之间'
  }
  return ''
}

async function save() {
  if (saving.value) return
  formError.value = validate()
  if (formError.value) return

  saving.value = true
  try {
    const updated = await updateThermalProtection({
      enabled: form.enabled,
      shutdown_celsius: Number(form.shutdown_celsius),
      resume_celsius: Number(form.resume_celsius),
      sample_seconds: Number(form.sample_seconds),
      sustained_readings: Number(form.sustained_readings),
      cooldown_minutes: Number(form.cooldown_minutes)
    })
    apply(updated)
    notify(form.enabled ? '高温保护设置已保存' : '高温保护已关闭')
  } catch (error) {
    if (!handleError(error)) formError.value = error.message
  } finally {
    saving.value = false
  }
}

function isHTTPURL(value) {
  return /^https?:\/\/.+/.test(value.trim())
}

function validateSSO() {
  if (!sso.enabled) return ''
  if (!isHTTPURL(sso.issuer)) return '请填写有效的 Issuer 地址（http(s)）'
  if (!sso.client_id.trim()) return '请填写客户端 ID'
  if (!sso.client_secret.trim() && !clientSecretSet.value) return '请填写客户端密钥'
  if (!isHTTPURL(sso.redirect_url)) return '请填写有效的回调地址（http(s)）'
  return ''
}

async function saveSSO() {
  if (savingSSO.value) return
  ssoError.value = validateSSO()
  if (ssoError.value) return

  savingSSO.value = true
  try {
    const updated = await updateSSO({
      enabled: sso.enabled,
      issuer: sso.issuer.trim(),
      client_id: sso.client_id.trim(),
      client_secret: sso.client_secret.trim(),
      redirect_url: sso.redirect_url.trim(),
      allowed_groups: sso.allowed_groups.trim(),
      dial_address: sso.dial_address.trim()
    })
    applySSO(updated)
    notify(sso.enabled ? '统一身份认证已开启，登录页将显示门户登录入口' : '统一身份认证已关闭')
  } catch (error) {
    if (!handleError(error)) ssoError.value = error.message
  } finally {
    savingSSO.value = false
  }
}
</script>

<template>
  <div class="settings-page">
    <section v-if="loading" class="panel-card">
      <p class="muted">正在加载系统设置…</p>
    </section>

    <section v-else-if="loadError" class="panel-card state-panel--inline">
      <h2>加载系统设置失败</h2>
      <p>{{ loadError }}</p>
      <button class="btn btn--ghost" type="button" @click="load">重新加载</button>
    </section>

    <template v-else>
      <section class="panel-card">
        <div class="panel-card__head">
          <div>
            <h2>开关操作二次确认</h2>
            <p class="muted">开启后，通过 MCP（语音/自动化）调用 GPIO、蓝牙或小米开关不会立即执行，而是在下方生成待确认操作，需在面板点击确认。默认关闭。</p>
          </div>
          <button
            class="switch"
            type="button"
            role="switch"
            aria-label="开关操作二次确认"
            :aria-checked="switchConfirm ? 'true' : 'false'"
            :disabled="savingSwitchConfirm"
            @click="toggleSwitchConfirm"
          >
            <span class="switch__track"><span class="switch__thumb"></span></span>
            <span class="switch__text">{{ switchConfirm ? '已开启' : '已关闭' }}</span>
          </button>
        </div>
        <div v-if="pendingSwitches.length" class="sensor-list">
          <article v-for="item in pendingSwitches" :key="item.id" class="sensor-row">
            <div class="sensor-row__main">
              <strong>{{ item.name || item.target }}</strong>
              <div class="sensor-row__meta">{{ item.kind }} · {{ item.on ? '开启' : '关闭' }} · 待确认</div>
            </div>
            <div class="sensor-row__actions">
              <button class="btn btn--primary btn--sm" type="button" @click="confirmSwitch(item)">确认执行</button>
              <button class="btn btn--ghost btn--sm" type="button" @click="cancelSwitch(item)">取消</button>
            </div>
          </article>
        </div>
        <p v-else class="muted">暂无待确认操作。</p>
        <button class="btn btn--ghost" type="button" @click="refreshPendingSwitches">刷新待确认列表</button>
      </section>
      <section class="panel-card">
        <div class="panel-card__head">
          <div>
            <h2>MCP 服务</h2>
            <p class="muted">允许 MCP 客户端使用独立令牌访问和控制设备。更改立即生效。</p>
            <p v-if="!mcp.available" class="muted">MCP 已通过启动参数禁用，修改启动参数并重启服务后才能开启。</p>
          </div>
          <button
            class="switch"
            type="button"
            role="switch"
            aria-label="启用 MCP 服务"
            :aria-checked="mcp.enabled ? 'true' : 'false'"
            :disabled="savingMCP || !mcp.available"
            @click="toggleMCP"
          >
            <span class="switch__track"><span class="switch__thumb"></span></span>
            <span class="switch__text">{{ mcp.enabled ? '已启用' : '已关闭' }}</span>
          </button>
        </div>
        <p class="settings-hint">配置包含具有设备控制权限的令牌，请勿泄露。地址使用当前访问的面板地址。</p>
        <button class="btn btn--ghost" type="button" :disabled="copyingMCP || !mcp.available" @click="copyMCPConfig">
          {{ copyingMCP ? '正在复制…' : '复制 MCP 配置 JSON' }}
        </button>
        <label v-if="manualMCPConfig" class="field">
          <span>请手动复制以下配置</span>
          <textarea ref="manualMCPInput" :value="manualMCPConfig" readonly rows="10" @focus="$event.target.select()"></textarea>
        </label>
      </section>
      <section class="panel-card">
        <div class="panel-card__head">
          <div>
            <h2>统一身份认证</h2>
            <p class="muted">接入 home-gate 门户单点登录。开启后登录页才会出现「使用门户单点登录」，本地密码登录始终保留作为应急通道。保存后立即生效。</p>
          </div>
          <button
            class="switch"
            type="button"
            role="switch"
            aria-label="启用统一身份认证"
            :aria-checked="sso.enabled ? 'true' : 'false'"
            @click="sso.enabled = !sso.enabled"
          >
            <span class="switch__track"><span class="switch__thumb"></span></span>
            <span class="switch__text">{{ sso.enabled ? '已开启' : '已关闭' }}</span>
          </button>
        </div>

        <form class="task-form" @submit.prevent="saveSSO">
          <div class="form-grid">
            <label class="field">
              <span>Issuer（门户地址）</span>
              <input v-model="sso.issuer" type="url" placeholder="http://raspberrypi.local" :disabled="!sso.enabled" />
            </label>
            <label class="field">
              <span>客户端 ID</span>
              <input v-model="sso.client_id" type="text" placeholder="pi-panel" :disabled="!sso.enabled" />
            </label>
            <label class="field">
              <span>客户端密钥</span>
              <input
                v-model="sso.client_secret"
                type="password"
                autocomplete="new-password"
                :placeholder="clientSecretSet ? '已设置（留空保持不变）' : '输入 home-gate 分配的密钥'"
                :disabled="!sso.enabled"
              />
            </label>
            <label class="field">
              <span>回调地址</span>
              <input v-model="sso.redirect_url" type="url" placeholder="http://raspberrypi.local:18090/oauth/callback" :disabled="!sso.enabled" />
            </label>
            <label class="field">
              <span>允许分组（可选，逗号分隔）</span>
              <input v-model="sso.allowed_groups" type="text" placeholder="admin,ops" :disabled="!sso.enabled" />
            </label>
            <label class="field">
              <span>拨号地址（可选）</span>
              <input v-model="sso.dial_address" type="text" placeholder="192.168.1.2:80" :disabled="!sso.enabled" />
            </label>
          </div>

          <p class="settings-hint">
            Issuer 必须与 home-gate 的 -issuer 完全一致，回调地址必须与门户中注册的值逐字一致。
            客户端密钥仅保存在面板数据目录（权限 0600），不会回显到浏览器。
            若浏览器能解析门户域名而本机不能（常见 mDNS 场景），可在「拨号地址」填写本机可访问的 IP:端口。
          </p>

          <p v-if="ssoError" class="form-error" role="alert">{{ ssoError }}</p>

          <div class="form-actions">
            <button class="btn btn--primary" type="submit" :disabled="savingSSO">
              {{ savingSSO ? '保存中…' : '保存设置' }}
            </button>
          </div>
        </form>
      </section>
      <section class="panel-card">
        <div class="panel-card__head">
          <div>
            <h2>SoC 高温保护</h2>
            <p class="muted">持续高温时自动关机，避免树莓派和 HAT 因过热受损。设置保存在面板数据目录。</p>
          </div>
          <button
            class="switch"
            type="button"
            role="switch"
            aria-label="启用高温保护"
            :aria-checked="form.enabled ? 'true' : 'false'"
            @click="form.enabled = !form.enabled"
          >
            <span class="switch__track"><span class="switch__thumb"></span></span>
            <span class="switch__text">{{ form.enabled ? '已启用' : '已关闭' }}</span>
          </button>
        </div>

        <div class="settings-status">
          <div>
            <span class="muted">当前温度</span>
            <strong>{{ currentTemperatureLabel }}</strong>
          </div>
          <div>
            <span class="muted">保护状态</span>
            <span class="settings-status__state" :class="`settings-status__state--${temperatureState.tone}`">
              {{ temperatureState.label }}
            </span>
          </div>
          <div>
            <span class="muted">上次触发</span>
            <strong>{{ lastTriggeredLabel }}</strong>
          </div>
        </div>

        <p v-if="settings && settings.last_error" class="form-error" role="alert">
          最近一次关机命令失败：{{ settings.last_error }}
        </p>

        <form class="task-form" @submit.prevent="save">
          <div class="form-grid">
            <label class="field">
              <span>关机温度（°C）</span>
              <input v-model.number="form.shutdown_celsius" type="number" min="60" max="110" step="0.5" required />
            </label>
            <label class="field">
              <span>解除温度（°C）</span>
              <input v-model.number="form.resume_celsius" type="number" min="30" max="108" step="0.5" required />
            </label>
            <label class="field">
              <span>检测间隔（秒）</span>
              <input v-model.number="form.sample_seconds" type="number" min="1" max="60" step="1" required />
            </label>
            <label class="field">
              <span>连续高温次数</span>
              <input v-model.number="form.sustained_readings" type="number" min="1" max="30" step="1" required />
            </label>
            <label class="field">
              <span>失败重试间隔（分钟）</span>
              <input v-model.number="form.cooldown_minutes" type="number" min="0" max="1440" step="1" required />
            </label>
          </div>

          <p class="settings-hint">
            默认配置为 {{ defaults.shutdown_celsius }}°C 触发、{{ defaults.resume_celsius }}°C 解除，
            每 {{ defaults.sample_seconds }} 秒检测一次，连续 {{ defaults.sustained_readings }} 次达到阈值后关机。
            关机命令需要面板服务具备对应权限。
          </p>

          <p v-if="formError" class="form-error" role="alert">{{ formError }}</p>

          <div class="form-actions">
            <button class="btn btn--ghost" type="button" @click="fillDefaults">填入默认值</button>
            <button class="btn btn--primary" type="submit" :disabled="saving">
              {{ saving ? '保存中…' : '保存设置' }}
            </button>
          </div>
        </form>
      </section>
    </template>
  </div>
</template>
