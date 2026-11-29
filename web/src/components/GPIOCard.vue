<script setup>
import { computed, ref } from 'vue'

const props = defineProps({
  gpio: { type: Object, required: true },
  pending: { type: Boolean, default: false }
})
defineEmits(['toggle', 'edit', 'temporary'])

const duration = ref(10)

const name = computed(() => props.gpio.alias || `GPIO ${props.gpio.pin}`)
const switchLabel = computed(() => `${name.value} 开关`)
// 反相引脚以低电平表示设备开启，开关和计数都按设备状态显示。
const deviceOn = computed(() =>
  props.gpio.inverted ? props.gpio.level === 0 : props.gpio.level === 1
)
const temporaryLabel = computed(() => {
  if (!props.gpio.temporary_until) return ''
  const date = new Date(props.gpio.temporary_until)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleTimeString('zh-CN', { hour: '2-digit', minute: '2-digit', hour12: false })
})
</script>

<template>
  <article
    class="pin"
    :data-gpio-pin="gpio.pin"
    :class="{ 'pin--on': deviceOn, 'pin--busy': pending, 'pin--warn': deviceOn && !gpio.managed }"
  >
    <div class="pin__top">
      <span class="pin__bcm">GPIO {{ gpio.pin }}</span>
      <button
        class="pin__edit"
        type="button"
        :aria-label="`设置 ${name} 的别名与电平语义`"
        title="设置别名与电平语义"
        @click="$emit('edit')"
      >
        <svg
          viewBox="0 0 24 24"
          width="17"
          height="17"
          fill="none"
          stroke="currentColor"
          stroke-width="1.8"
          stroke-linecap="round"
          stroke-linejoin="round"
          aria-hidden="true"
        >
          <path d="M12 20h9" />
          <path d="M16.5 3.5a2.1 2.1 0 0 1 3 3L7 19l-4 1 1-4Z" />
        </svg>
      </button>
    </div>

    <div class="pin__body">
      <h2 class="pin__alias" :class="{ 'pin__alias--empty': !gpio.alias }">
        {{ gpio.alias || '未命名' }}
      </h2>
      <p class="pin__level">
        <span class="pin__level-dot" aria-hidden="true"></span>
        {{ gpio.level === 1 ? '高电平' : '低电平' }}
        <span v-if="gpio.inverted" class="pin__inverted">低电平为开</span>
        <span v-if="deviceOn && !gpio.managed" class="pin__warn">未接管</span>
      </p>
    </div>

    <div class="pin__foot">
      <span class="pin__physical">物理 {{ gpio.physical_pin }}</span>
      <button
        class="switch"
        type="button"
        role="switch"
        :aria-checked="deviceOn ? 'true' : 'false'"
        :aria-label="switchLabel"
        :disabled="pending"
        @click="$emit('toggle')"
      >
        <span class="switch__track" aria-hidden="true">
          <span class="switch__thumb"></span>
        </span>
        <span class="switch__text">{{ pending ? '…' : deviceOn ? '开' : '关' }}</span>
      </button>
    </div>

    <div class="pin__temporary">
      <label class="pin__temporary-label" :for="`timer-${gpio.pin}`">临时开</label>
      <select
        :id="`timer-${gpio.pin}`"
        v-model.number="duration"
        class="pin__duration"
        aria-label="临时开启时长"
        :disabled="pending"
      >
        <option :value="5">5 分钟</option>
        <option :value="10">10 分钟</option>
        <option :value="30">30 分钟</option>
        <option :value="60">60 分钟</option>
      </select>
      <button
        class="btn btn--ghost btn--sm"
        type="button"
        :disabled="pending"
        :aria-label="`临时打开 ${name} 并在 ${duration} 分钟后关闭`"
        @click="$emit('temporary', duration)"
      >
        开启
      </button>
    </div>
    <p v-if="temporaryLabel" class="pin__timer-state">
      {{ temporaryLabel }} 自动关闭
    </p>
  </article>
</template>
