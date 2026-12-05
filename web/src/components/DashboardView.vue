<script setup>
import { computed } from 'vue'

const props = defineProps({
  system: { type: Object, default: null },
  metrics: { type: Object, default: null },
  gpios: { type: Array, default: () => [] },
  sensors: { type: Object, default: () => ({}) },
  bluetoothSwitches: { type: Array, default: () => [] },
  bluetoothPending: { type: Object, default: () => ({}) },
  live: { type: Boolean, default: false },
  lastUpdate: { type: String, default: '' }
})
const emit = defineEmits(['toggle', 'navigate', 'bluetooth-update'])

const temperature = computed(() => props.system && props.system.temperature)
const modelLabel = computed(() =>
  (props.system && props.system.board && props.system.board.model) ||
  (props.system && props.system.model) ||
  (props.system && props.system.hostname) ||
  'Raspberry Pi'
)
const sensorList = computed(() => props.sensors.sensors || [])
const activeSensors = computed(() => sensorList.value.filter(item => item.enabled))
const onGPIOs = computed(() => props.gpios.filter(isOn))
const switchGPIOs = computed(() => props.gpios.filter(gpio => Boolean(gpio.alias) || gpio.managed))
const cpuPercent = computed(() => readPercent(props.metrics && props.metrics.cpu_percent))
const memory = computed(() => props.metrics && props.metrics.memory)
const disk = computed(() => props.metrics && props.metrics.disk)
const updateLabel = computed(() => {
  if (!props.lastUpdate) return ''
  const date = new Date(props.lastUpdate)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleTimeString('zh-CN', { hour12: false })
})

function isOn(gpio) {
  return gpio.inverted ? gpio.level === 0 : gpio.level === 1
}

function readPercent(value) {
  return typeof value === 'number' && Number.isFinite(value) ? value : null
}

function formatPercent(value) {
  const percentValue = readPercent(value)
  return percentValue === null ? '不可用' : `${percentValue.toFixed(1)}%`
}

function formatBytes(value) {
  if (typeof value !== 'number' || !Number.isFinite(value) || value <= 0) return '不可用'
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB']
  let size = value
  let unit = 0
  while (size >= 1024 && unit < units.length - 1) {
    size /= 1024
    unit += 1
  }
  return `${size.toFixed(unit === 0 ? 0 : 1)} ${units[unit]}`
}

function temperatureLabel(value) {
  if (typeof value !== 'number' || !Number.isFinite(value)) return '不可用'
  return `${value.toFixed(1)}°C`
}

function gpioLabel(gpio) {
  return gpio.alias || `GPIO ${gpio.pin}`
}
</script>

<template>
  <div class="dashboard-page">
    <section class="dashboard-head">
      <div>
        <h1>面板概览</h1>
        <p class="muted">{{ modelLabel }} · 设备状态一览</p>
        <p class="dashboard-live" :class="{ 'dashboard-live--on': live }">
          <span class="live-dot" aria-hidden="true"></span>
          <span>{{ live ? '实时连接' : '单次加载' }}</span>
          <span v-if="updateLabel">· {{ updateLabel }} 更新</span>
        </p>
      </div>
    </section>

    <section class="statusbar" aria-label="面板概况">
      <div class="statusbar__summary">
        <span class="live-dot" aria-hidden="true"></span>
        <span><strong>{{ onGPIOs.length }}</strong> / {{ gpios.length }} 个引脚已开启</span>
      </div>
      <div v-if="system" class="statusbar__system">
        <span>{{ modelLabel }}</span>
        <span class="dot-sep">·</span>
        <span class="mono">{{ system.backend }}</span>
      </div>
    </section>

    <section class="dashboard-grid" aria-label="设备资源">
      <article class="metric-card">
        <span class="metric-card__label">SoC 温度</span>
        <strong class="metric-card__value">{{ temperatureLabel(temperature && temperature.celsius) }}</strong>
        <span class="metric-card__foot">{{ (temperature && temperature.source) || '未检测到温度传感器' }}</span>
      </article>

      <article class="metric-card">
        <span class="metric-card__label">CPU 用量</span>
        <strong class="metric-card__value">{{ formatPercent(cpuPercent) }}</strong>
        <div class="metric-bar" aria-hidden="true">
          <span :style="{ width: `${cpuPercent || 0}%` }"></span>
        </div>
      </article>

      <article class="metric-card">
        <span class="metric-card__label">内存用量</span>
        <strong class="metric-card__value">{{ formatPercent(memory && memory.percent) }}</strong>
        <div class="metric-bar" aria-hidden="true">
          <span :style="{ width: `${(memory && memory.percent) || 0}%` }"></span>
        </div>
        <span class="metric-card__foot">{{ formatBytes(memory && memory.used_bytes) }} / {{ formatBytes(memory && memory.total_bytes) }}</span>
      </article>

      <article class="metric-card">
        <span class="metric-card__label">磁盘用量</span>
        <strong class="metric-card__value">{{ formatPercent(disk && disk.percent) }}</strong>
        <div class="metric-bar" aria-hidden="true">
          <span :style="{ width: `${(disk && disk.percent) || 0}%` }"></span>
        </div>
        <span class="metric-card__foot">{{ formatBytes(disk && disk.used_bytes) }} / {{ formatBytes(disk && disk.total_bytes) }}</span>
      </article>
    </section>

    <section class="panel-card dashboard-section">
      <div class="panel-card__head">
        <div>
          <h2>传感器读数</h2>
          <p class="muted">DS18B20 等读数类传感器，数据来自 Linux sysfs。</p>
        </div>
        <button class="btn btn--ghost btn--sm" type="button" @click="emit('navigate', 'sensors')">
          管理传感器
        </button>
      </div>

      <div v-if="!activeSensors.length" class="dashboard-empty">
        <p>还没有启用的传感器。</p>
        <button class="btn btn--primary btn--sm" type="button" @click="emit('navigate', 'sensors')">
          添加传感器
        </button>
      </div>
      <div v-else class="sensor-readings">
        <article v-for="item in activeSensors" :key="item.id" class="sensor-reading">
          <span class="sensor-reading__name">{{ item.name }}</span>
          <strong>{{ item.reading ? temperatureLabel(item.reading.celsius) : '—' }}</strong>
          <span class="sensor-reading__meta">
            {{ item.reading ? `GPIO ${item.pin} · ${item.reading.address || '自动发现'}` : (item.error || '等待读数') }}
          </span>
        </article>
      </div>
    </section>

    <section class="panel-card dashboard-section">
      <div class="panel-card__head">
        <div>
          <h2>电子开关</h2>
          <p class="muted">GPIO 和蓝牙开关。蓝牙显示上次读取的状态，可手动刷新。</p>
        </div>
        <button class="btn btn--ghost btn--sm" type="button" @click="emit('navigate', 'gpio')">
          管理 GPIO
        </button>
      </div>

      <div v-if="!switchGPIOs.length && !bluetoothSwitches.length" class="dashboard-empty">
        <p>还没有电子开关。给 GPIO 设置别名或切换过电平后，就会显示在这里。</p>
        <button class="btn btn--primary btn--sm" type="button" @click="emit('navigate', 'gpio')">
          管理 GPIO
        </button>
      </div>
      <div v-else class="switch-list">
        <article
          v-for="gpio in switchGPIOs"
          :key="gpio.pin"
          class="switch-row"
          :class="{ 'switch-row--on': isOn(gpio) }"
        >
          <div class="switch-row__info">
            <strong>{{ gpioLabel(gpio) }}</strong>
            <span>GPIO {{ gpio.pin }} · {{ gpio.inverted ? '低电平开启' : '高电平开启' }}</span>
          </div>
          <button
            class="switch"
            type="button"
            role="switch"
            :aria-label="`${isOn(gpio) ? '关闭' : '打开'} ${gpioLabel(gpio)}`"
            :aria-checked="isOn(gpio) ? 'true' : 'false'"
            @click="emit('toggle', gpio)"
          >
            <span class="switch__track"><span class="switch__thumb"></span></span>
            <span class="switch__text">{{ isOn(gpio) ? '已开启' : '已关闭' }}</span>
          </button>
        </article>
        <article v-for="device in bluetoothSwitches" :key="device.id" class="switch-row" :class="{ 'switch-row--on': device.on === true }">
          <div class="switch-row__info">
            <strong>{{ device.name }}</strong>
            <span>蓝牙 · {{ device.error || (device.on == null ? '状态未知' : `上次读取：${device.on ? '已开启' : '已关闭'}`) }}</span>
            <span v-if="device.observed_at">读取时间：{{ new Date(device.observed_at).toLocaleString('zh-CN') }}</span>
            <span v-if="device.type === 'midea_ac'">空调开关可能影响无法读取的高级设置</span>
          </div>
          <div class="sensor-row__actions">
            <button class="btn btn--ghost btn--sm" type="button" :disabled="bluetoothPending[device.id]" @click="emit('bluetooth-update', device)">读取状态</button>
            <button v-if="device.on == null" class="btn btn--ghost btn--sm" type="button" :disabled="bluetoothPending[device.id]" @click="emit('bluetooth-update', device, true)">开启</button>
            <button v-if="device.on == null" class="btn btn--ghost btn--sm" type="button" :disabled="bluetoothPending[device.id]" @click="emit('bluetooth-update', device, false)">关闭</button>
            <button v-else class="switch" type="button" role="switch" :disabled="bluetoothPending[device.id]"
              :aria-label="`${device.on ? '关闭' : '打开'} ${device.name}`" :aria-checked="device.on ? 'true' : 'false'"
              @click="emit('bluetooth-update', device, !device.on)">
              <span class="switch__track"><span class="switch__thumb"></span></span>
              <span class="switch__text">{{ device.on ? '已开启' : '已关闭' }}</span>
            </button>
          </div>
        </article>
      </div>
    </section>
  </div>
</template>
