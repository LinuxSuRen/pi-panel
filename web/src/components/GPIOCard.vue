<script setup>
import { computed } from 'vue'

const props = defineProps({
  gpio: { type: Object, required: true },
  pending: { type: Boolean, default: false }
})
defineEmits(['toggle', 'edit'])

const name = computed(() => props.gpio.alias || `GPIO ${props.gpio.pin}`)
const switchLabel = computed(() => `${name.value} 开关`)
</script>

<template>
  <article
    class="pin"
    :class="{ 'pin--on': gpio.level === 1, 'pin--busy': pending, 'pin--warn': gpio.level === 1 && !gpio.managed }"
  >
    <div class="pin__top">
      <span class="pin__bcm">GPIO {{ gpio.pin }}</span>
      <button
        class="pin__edit"
        type="button"
        :aria-label="`设置 ${name} 的别名`"
        title="设置别名"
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
        <span v-if="gpio.level === 1 && !gpio.managed" class="pin__warn">未接管</span>
      </p>
    </div>

    <div class="pin__foot">
      <span class="pin__physical">物理 {{ gpio.physical_pin }}</span>
      <button
        class="switch"
        type="button"
        role="switch"
        :aria-checked="gpio.level === 1 ? 'true' : 'false'"
        :aria-label="switchLabel"
        :disabled="pending"
        @click="$emit('toggle')"
      >
        <span class="switch__track" aria-hidden="true">
          <span class="switch__thumb"></span>
        </span>
        <span class="switch__text">{{ pending ? '…' : gpio.level === 1 ? '开' : '关' }}</span>
      </button>
    </div>
  </article>
</template>
