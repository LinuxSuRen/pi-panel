<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { getSettings, updateThermalProtection } from '../api'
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
const loadError = ref('')
const formError = ref('')
const settings = ref(null)
const status = ref({})
const form = reactive({ ...defaults })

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

async function load() {
  loading.value = true
  loadError.value = ''
  try {
    const payload = await getSettings()
    apply(payload.thermal || defaults)
    status.value = payload.status || {}
  } catch (error) {
    if (!handleError(error)) loadError.value = error.message
  } finally {
    loading.value = false
  }
}

onMounted(load)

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
