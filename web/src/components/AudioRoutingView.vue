<script setup>
import { onMounted, ref } from 'vue'
import { getAudioRouting, setAudioProfile, setDefaultAudioDevice } from '../api'
import { notify } from '../toast'

const emit = defineEmits(['auth-error'])
const routing = ref(null)
const loading = ref(true)
const pending = ref('')
const error = ref('')
const bluetoothCards = ref([])

async function load() {
  loading.value = true
  error.value = ''
  try {
    routing.value = await getAudioRouting()
    bluetoothCards.value = (routing.value?.cards || []).filter(card => card.name.startsWith('bluez_card.'))
  } catch (err) {
    emit('auth-error', err)
    if (err.code !== 'unauthorized' && err.code !== 'password_change_required') {
      error.value = err.message
      routing.value = null
    }
  } finally {
    loading.value = false
  }
}

async function setRoute(direction, event) {
  const device = event.target.value
  if (!device || pending.value) return
  pending.value = direction
  error.value = ''
  try {
    await setDefaultAudioDevice(direction, device)
    await load()
    notify(direction === 'output' ? '默认音频输出已切换' : '默认音频输入已切换')
  } catch (err) {
    emit('auth-error', err)
    if (err.code !== 'unauthorized' && err.code !== 'password_change_required') {
      error.value = err.message
      notify(err.message, 'error')
      await load()
    }
  } finally {
    pending.value = ''
  }
}

async function setProfile(card, event) {
  const profile = event.target.value
  if (!profile || pending.value) return
  pending.value = 'profile'
  error.value = ''
  try {
    await setAudioProfile(card.name, profile)
    await load()
    notify('蓝牙耳机音频模式已切换')
  } catch (err) {
    emit('auth-error', err)
    if (err.code !== 'unauthorized' && err.code !== 'password_change_required') {
      error.value = err.message
      notify(err.message, 'error')
      await load()
    }
  } finally {
    pending.value = ''
  }
}

onMounted(load)
</script>

<template>
  <section class="panel-card audio-routing" aria-label="音频设备选择">
    <div class="panel-card__head">
      <div>
        <h2>音频设备选择</h2>
        <p class="muted">切换系统默认输入和输出；蓝牙耳机需要系统已启用 Bluetooth 音频服务。</p>
      </div>
      <button class="btn btn--ghost btn--sm" type="button" :disabled="loading || !!pending" @click="load">
        {{ loading ? '读取中…' : '刷新设备' }}
      </button>
    </div>
    <p v-if="error" class="settings-hint" role="alert">{{ error }}</p>
    <p v-else-if="loading" class="muted" role="status">正在读取系统音频设备…</p>
    <template v-else-if="routing">
      <p v-if="routing.note" class="bus-item__note" role="status">{{ routing.note }}</p>
      <div v-if="routing.available && bluetoothCards.length" class="audio-routing__profiles">
        <p class="muted">A2DP 提供高音质播放，不带耳机麦克风；HFP/HSP 可提供麦克风，播放音质会降低。</p>
        <label v-for="card in bluetoothCards" :key="card.name" class="field">
          {{ card.description || card.name }} 音频模式
          <select
            :value="card.active_profile"
            :disabled="!!pending"
            @change="setProfile(card, $event)"
          >
            <option
              v-for="profile in card.profiles"
              :key="profile.name"
              :value="profile.name"
              :disabled="!profile.available"
            >{{ profile.description }}</option>
          </select>
        </label>
      </div>
      <div v-if="routing.available" class="audio-routing__grid">
        <label class="field">
          音频输出
          <select
            :value="routing.default_output"
            :disabled="!!pending || !routing.outputs.length"
            @change="setRoute('output', $event)"
          >
            <option v-if="!routing.outputs.length" value="">没有可用输出设备</option>
            <option v-for="device in routing.outputs" :key="device.name" :value="device.name">
              {{ device.description }}
            </option>
          </select>
        </label>
        <label class="field">
          音频输入
          <select
            :value="routing.default_input"
            :disabled="!!pending || !routing.inputs.length"
            @change="setRoute('input', $event)"
          >
            <option v-if="!routing.inputs.length" value="">没有可用输入设备</option>
            <option v-for="device in routing.inputs" :key="device.name" :value="device.name">
              {{ device.description }}
            </option>
          </select>
        </label>
      </div>
      <p v-if="pending" class="muted" role="status">
        {{ pending === 'profile' ? '正在切换蓝牙音频模式…' : `正在切换默认${pending === 'output' ? '输出' : '输入'}设备…` }}
      </p>
      <p v-if="routing.backend" class="muted audio-routing__backend">音频接口：{{ routing.backend }}</p>
    </template>
  </section>
</template>
