<script setup>
import { nextTick, onMounted, ref } from 'vue'
import { setPinConfig } from '../api'

const props = defineProps({
  gpio: { type: Object, required: true }
})
const emit = defineEmits(['close', 'saved', 'auth-error'])

const dialog = ref(null)
const input = ref(null)
const alias = ref(props.gpio.alias || '')
const inverted = ref(Boolean(props.gpio.inverted))
const saving = ref(false)
const error = ref('')

onMounted(async () => {
  dialog.value.showModal()
  await nextTick()
  if (input.value) {
    input.value.focus()
    input.value.select()
  }
})

function close() {
  if (dialog.value) dialog.value.close()
}

function onBackdrop(event) {
  if (event.target === dialog.value) close()
}

async function save(value = alias.value) {
  const trimmed = value.trim()
  if (trimmed === (props.gpio.alias || '') && inverted.value === Boolean(props.gpio.inverted)) {
    close()
    return
  }
  saving.value = true
  error.value = ''
  try {
    const updated = await setPinConfig(props.gpio.pin, {
      alias: trimmed,
      inverted: inverted.value
    })
    emit('saved', updated)
  } catch (err) {
    if (err.code === 'unauthorized' || err.code === 'password_change_required') {
      emit('auth-error', err)
    } else {
      error.value = err.message
    }
  } finally {
    saving.value = false
  }
}

function clearAlias() {
  if (!props.gpio.alias) return
  save('')
}
</script>

<template>
  <dialog ref="dialog" class="modal" @close="emit('close')" @click="onBackdrop">
    <form class="modal__panel" @submit.prevent="save()">
      <header class="modal__head">
        <h2>引脚设置</h2>
        <p>GPIO {{ gpio.pin }} · 物理引脚 {{ gpio.physical_pin }}</p>
      </header>

      <label class="field">
        别名
        <input
          ref="input"
          v-model="alias"
          maxlength="32"
          placeholder="例如：摄像头开关"
          spellcheck="false"
          @keydown.enter.prevent="save()"
        />
      </label>
      <p class="field-hint">最多 32 个字符。留空保存即清除别名。</p>

      <label class="field">
        电平语义
        <select v-model="inverted">
          <option :value="false">高电平开启（默认）</option>
          <option :value="true">低电平开启（反相）</option>
        </select>
      </label>
      <p class="field-hint">低电平触发的继电器请选「低电平开启」；面板会按设备状态显示开/关。</p>
      <p v-if="error" class="form-error" role="alert">{{ error }}</p>

      <footer class="modal__foot">
        <button
          v-if="gpio.alias"
          class="btn btn--danger-ghost"
          type="button"
          :disabled="saving"
          @click="clearAlias"
        >
          清除别名
        </button>
        <span class="spacer"></span>
        <button class="btn btn--ghost" type="button" :disabled="saving" @click="close">取消</button>
        <button class="btn btn--primary" type="submit" :disabled="saving">
          {{ saving ? '保存中…' : '保存' }}
        </button>
      </footer>
    </form>
  </dialog>
</template>
