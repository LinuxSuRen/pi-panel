<script setup>
import { computed } from 'vue'
import AudioRoutingView from './AudioRoutingView.vue'

const props = defineProps({
  board: { type: Object, default: () => ({}) },
  temperature: { type: Object, default: null },
  buses: { type: Object, default: () => ({}) },
  audio: { type: Object, default: () => ({}) },
  gpios: { type: Array, default: () => [] }
})

defineEmits(['select', 'auth-error'])

const roleLabels = {
  gpio: '可控制',
  power: '电源',
  ground: '接地',
  reserved: '保留'
}

const legend = [
  { role: 'gpio', label: 'GPIO 输出' },
  { role: 'power', label: '电源' },
  { role: 'ground', label: '接地' },
  { role: 'reserved', label: '保留 / HAT' }
]

const pinout = computed(() =>
  Array.isArray(props.board.pinout) ? props.board.pinout : []
)
const leftPins = computed(() => pinout.value.filter(pin => pin.number % 2 === 1))
const rightPins = computed(() => pinout.value.filter(pin => pin.number % 2 === 0))
const gpioByBCM = computed(() => new Map(props.gpios.map(gpio => [gpio.pin, gpio])))
const headerSize = computed(() => props.board.header_pins || pinout.value.length || 40)
const model = computed(() => props.board.model || '未识别的树莓派')
const detectedText = computed(() => {
  if (props.board.detected) {
    return props.board.revision
      ? `根据修订版本 ${props.board.revision} 自动识别`
      : '已识别树莓派硬件'
  }
  return '未能读取硬件修订版本，按标准排针展示'
})
const temperatureLabel = computed(() => {
  const value = props.temperature && props.temperature.celsius
  if (typeof value !== 'number' || !Number.isFinite(value)) return ''
  return `${value.toFixed(1)}°C`
})
const busList = computed(() => [
  { key: 'i2c', label: 'I2C', description: '传感器、OLED、扩展板', ...(props.buses.i2c || {}) },
  { key: 'spi', label: 'SPI', description: '显示屏、Flash、无线模块', ...(props.buses.spi || {}) },
  { key: 'uart', label: 'UART', description: '串口设备、调试控制台', ...(props.buses.uart || {}) }
])
const audioCards = computed(() =>
  Array.isArray(props.audio.cards) ? props.audio.cards : []
)
const audioList = computed(() => [
  { key: 'output', label: '音频输出', description: '3.5mm 耳机 / HDMI / USB 声卡', ...(props.audio.output || {}) },
  { key: 'input', label: '音频输入', description: 'USB 麦克风 / I2S 麦克风', ...(props.audio.input || {}) }
])
const facts = computed(() => {
  const value = props.board
  return [
    { label: '型号', text: model.value },
    { label: '修订版本', text: value.revision },
    { label: '处理器', text: value.processor },
    { label: '内存', text: value.memory },
    { label: '制造商', text: value.manufacturer },
    { label: '排针', text: `${headerSize.value} Pin` },
    { label: 'SoC 温度', text: temperatureLabel.value }
  ].filter(fact => fact.text)
})

function isControllable(pin) {
  return pin.role === 'gpio' && pin.bcm > 1
}

function isDeviceOn(gpio) {
  return gpio.inverted ? gpio.level === 0 : gpio.level === 1
}

function busState(bus) {
  if (bus.enabled) return { label: '已启用', tone: 'on' }
  if (bus.configured) return { label: '待重启', tone: 'pending' }
  return { label: '未启用', tone: 'off' }
}

function deviceList(bus) {
  return bus.devices && bus.devices.length ? bus.devices.join('、') : '无设备节点'
}

function audioState(audio) {
  if (audio.enabled) return { label: '可用', tone: 'on' }
  return { label: '不可用', tone: 'off' }
}

function audioDevices(audio) {
  if (audio.devices && audio.devices.length) return audio.devices.join('、')
  return audio.key === 'input' ? '无采集设备' : '无播放设备'
}

function detail(pin) {
  const gpio = gpioByBCM.value.get(pin.bcm)
  if (gpio && gpio.alias) {
    return `${gpio.alias} · ${isDeviceOn(gpio) ? '开' : '关'}`
  }
  if (gpio && isDeviceOn(gpio)) return '当前开启'
  if (pin.function) return pin.function
  return roleLabels[pin.role] || ''
}

function pinLabel(pin) {
  const gpio = gpioByBCM.value.get(pin.bcm)
  const name = (gpio && gpio.alias) || pin.name
  if (!isControllable(pin)) return `${name}，物理引脚 ${pin.number}，${roleLabels[pin.role] || pin.role}`
  const state = gpio ? `，当前${isDeviceOn(gpio) ? '开启' : '关闭'}` : ''
  return `${name}，BCM ${pin.bcm}，物理引脚 ${pin.number}${state}，点击查看控制面板卡片`
}
</script>

<template>
  <section class="board-page" aria-label="树莓派引脚布局">
    <header class="board-page__head">
      <div>
        <p class="eyebrow">硬件识别 · 引脚布局</p>
        <h1>{{ model }}</h1>
        <p class="muted">{{ detectedText }}</p>
      </div>
      <span class="chip chip--mono">{{ headerSize }} Pin Header</span>
    </header>

    <div class="board-facts">
      <div v-for="fact in facts" :key="fact.label" class="board-fact">
        <span>{{ fact.label }}</span>
        <strong>{{ fact.text }}</strong>
      </div>
    </div>

    <section class="bus-status" aria-label="总线状态">
      <div class="bus-status__head">
        <div>
          <h2>总线状态</h2>
          <p>只读检测设备节点与启动配置；修改配置或启用设备通常需要重启。</p>
        </div>
      </div>
      <div class="bus-grid">
        <article
          v-for="bus in busList"
          :key="bus.key"
          class="bus-item"
          :class="`bus-item--${busState(bus).tone}`"
        >
          <div class="bus-item__head">
            <h3>{{ bus.label }}</h3>
            <span class="bus-state">{{ busState(bus).label }}</span>
          </div>
          <p class="bus-item__desc">{{ bus.description }}</p>
          <p class="bus-item__line">
            <span class="bus-item__label">设备节点</span>
            <span class="mono">{{ deviceList(bus) }}</span>
          </p>
          <p v-if="bus.config && bus.config.length" class="bus-item__line">
            <span class="bus-item__label">配置</span>
            <span class="mono">{{ bus.config.join(' · ') }}</span>
          </p>
          <p v-if="bus.note" class="bus-item__note">{{ bus.note }}</p>
        </article>
      </div>
    </section>

    <section class="bus-status" aria-label="音频状态">
      <div class="bus-status__head">
        <div>
          <h2>音频输入 / 输出</h2>
          <p>只读检测 ALSA 声卡、播放与采集设备；树莓派没有内置麦克风，录音需要外接设备。</p>
        </div>
      </div>
      <p v-if="audioCards.length" class="audio-cards">
        <span class="bus-item__label">声卡</span>
        <span class="mono">{{ audioCards.join(' · ') }}</span>
      </p>
      <div class="bus-grid">
        <article
          v-for="audio in audioList"
          :key="audio.key"
          class="bus-item"
          :class="`bus-item--${audioState(audio).tone}`"
        >
          <div class="bus-item__head">
            <h3>{{ audio.label }}</h3>
            <span class="bus-state">{{ audioState(audio).label }}</span>
          </div>
          <p class="bus-item__desc">{{ audio.description }}</p>
          <p class="bus-item__line">
            <span class="bus-item__label">设备</span>
            <span class="mono">{{ audioDevices(audio) }}</span>
          </p>
          <p v-if="audio.note" class="bus-item__note">{{ audio.note }}</p>
        </article>
      </div>
    </section>
    <AudioRoutingView @auth-error="$emit('auth-error', $event)" />

    <div class="board-card">
      <div class="board-card__head">
        <div>
          <h2>{{ headerSize }} Pin GPIO 排针</h2>
          <p>从板子正面看，左侧为奇数码，右侧为偶数码；下方为靠近 USB / 网口的一侧。</p>
        </div>
        <ul class="board-legend" aria-label="引脚类型图例">
          <li v-for="item in legend" :key="item.role">
            <span class="legend-dot" :class="`legend-dot--${item.role}`" aria-hidden="true"></span>
            {{ item.label }}
          </li>
        </ul>
      </div>

      <div class="board-layout" :style="{ '--header-rows': Math.ceil(headerSize / 2) }">
        <div class="board-layout__side">
          <component
            :is="isControllable(pin) ? 'button' : 'div'"
            v-for="pin in leftPins"
            :key="pin.number"
            class="header-pin"
            :class="[
              `header-pin--${pin.role}`,
              isControllable(pin) && gpioByBCM.get(pin.bcm) && isDeviceOn(gpioByBCM.get(pin.bcm))
                ? 'header-pin--on'
                : ''
            ]"
            :type="isControllable(pin) ? 'button' : undefined"
            :aria-label="isControllable(pin) ? pinLabel(pin) : undefined"
            @click="isControllable(pin) && $emit('select', pin.bcm)"
          >
            <span class="header-pin__number">{{ pin.number }}</span>
            <span class="header-pin__name">{{ pin.name }}</span>
            <span class="header-pin__role">{{ roleLabels[pin.role] || pin.role }}</span>
            <span class="header-pin__detail">{{ detail(pin) }}</span>
          </component>
        </div>

        <div class="board-layout__spacer" aria-hidden="true">
          <span>GPIO HEADER</span>
          <span class="board-layout__notch"></span>
          <span>USB / 网口</span>
        </div>

        <div class="board-layout__side">
          <component
            :is="isControllable(pin) ? 'button' : 'div'"
            v-for="pin in rightPins"
            :key="pin.number"
            class="header-pin"
            :class="[
              `header-pin--${pin.role}`,
              isControllable(pin) && gpioByBCM.get(pin.bcm) && isDeviceOn(gpioByBCM.get(pin.bcm))
                ? 'header-pin--on'
                : ''
            ]"
            :type="isControllable(pin) ? 'button' : undefined"
            :aria-label="isControllable(pin) ? pinLabel(pin) : undefined"
            @click="isControllable(pin) && $emit('select', pin.bcm)"
          >
            <span class="header-pin__number">{{ pin.number }}</span>
            <span class="header-pin__name">{{ pin.name }}</span>
            <span class="header-pin__role">{{ roleLabels[pin.role] || pin.role }}</span>
            <span class="header-pin__detail">{{ detail(pin) }}</span>
          </component>
        </div>
      </div>

      <p class="board-card__hint">
        点击任意 GPIO 可返回控制面板并定位到对应卡片。ID_SD / ID_SC 用于 HAT 识别，默认不作为输出引脚。
      </p>
    </div>
  </section>
</template>
