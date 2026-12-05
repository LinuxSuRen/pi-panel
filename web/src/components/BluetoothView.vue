<script setup>
import { onBeforeUnmount, onMounted, ref } from 'vue'
import {
  addBluetoothDevice, deleteBluetoothDevice, getBluetoothDevices,
  getBluetoothStatus, discoverBluetoothDevices, setBluetoothPower,
  startBluetoothPairing, getBluetoothPairing, replyBluetoothPairing, cancelBluetoothPairing
} from '../api'
import { notify } from '../toast'

const emit = defineEmits(['auth-error'])
const devices = ref([])
const candidates = ref([])
const states = ref({})
const busy = ref(false)
const scanned = ref(false)
const error = ref('')
const names = ref({})
const pairing = ref(null)
const pairInput = ref('')
const replying = ref(false)
let disposed = false

const typeNames = {
  midea_ac: '美的空调', headphones: '耳机', phone: '手机', computer: '电脑',
  network: '网络设备', audio: '音频设备', peripheral: '外设', imaging: '影像设备',
  wearable: '穿戴设备', toy: '玩具', health: '健康设备', unknown: '未知类型'
}

function typeName(item) {
  return item.type ? (typeNames[item.type] || '未知类型') : '美的风扇'
}

function showError(err) {
  emit('auth-error', err)
  if (err.code === 'unauthorized' || err.code === 'password_change_required') return
  error.value = err.message
  notify(err.message, 'error')
}

async function load() {
  try {
    devices.value = await getBluetoothDevices()
  } catch (err) {
    showError(err)
  }
}

async function scan() {
  if (busy.value) return
  busy.value = true
  error.value = ''
  candidates.value = []
  scanned.value = false
  try {
    candidates.value = await discoverBluetoothDevices()
    scanned.value = true
    names.value = Object.fromEntries(candidates.value.map(item => [item.id, item.name]))
  } catch (err) {
    showError(err)
  } finally {
    busy.value = false
  }
}

async function add(item) {
  if (busy.value) return
  if (item.type && item.type !== 'midea_ac') {
    await pair(item)
    return
  }
  busy.value = true
  error.value = ''
  try {
    const result = await addBluetoothDevice(item.id, names.value[item.id])
    states.value = { ...states.value, [item.id]: result }
    candidates.value = candidates.value.filter(candidate => candidate.id !== item.id)
    await load()
    notify('蓝牙设备已添加')
  } catch (err) {
    showError(err)
  } finally {
    busy.value = false
  }
}

async function pair(item) {
  busy.value = true
  error.value = ''
  try {
    pairing.value = await startBluetoothPairing(item.id, names.value[item.id])
    const id = pairing.value.id
    if (disposed) {
      await cancelBluetoothPairing(id)
      return
    }
    while (!disposed && pairing.value && pairing.value.state === 'pairing') {
      await new Promise(resolve => setTimeout(resolve, 750))
      if (disposed || !pairing.value) break
      pairing.value = await getBluetoothPairing(id)
    }
    if (disposed || !pairing.value) return
    if (pairing.value.state === 'complete') {
      candidates.value = candidates.value.filter(candidate => candidate.id !== item.id)
      await load()
      notify('蓝牙设备已配对并添加')
    } else {
      error.value = '蓝牙配对未完成，请确认设备处于配对模式后重试'
      notify(error.value, 'error')
    }
  } catch (err) {
    showError(err)
  } finally {
    pairing.value = null
    pairInput.value = ''
    busy.value = false
  }
}

async function replyPairing(value) {
  if (!pairing.value?.prompt || replying.value) return
  replying.value = true
  try {
    await replyBluetoothPairing(pairing.value.id, pairing.value.prompt_id, value)
    pairInput.value = ''
    pairing.value = { ...pairing.value, prompt: null }
  } catch (err) {
    showError(err)
  } finally {
    replying.value = false
  }
}

async function cancelPairing() {
  if (!pairing.value) return
  try {
    await cancelBluetoothPairing(pairing.value.id)
  } catch (err) {
    showError(err)
  }
}

async function status(item) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await getBluetoothStatus(item.id)
    states.value = { ...states.value, [item.id]: result }
  } catch (err) {
    const next = { ...states.value }
    delete next[item.id]
    states.value = next
    showError(err)
  } finally {
    busy.value = false
  }
}

async function power(item, on) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await setBluetoothPower(item.id, on)
    states.value = { ...states.value, [item.id]: result }
    notify(result.power ? '设备已开启' : '设备已关闭')
  } catch (err) {
    const next = { ...states.value }
    delete next[item.id]
    states.value = next
    showError(err)
  } finally {
    busy.value = false
  }
}

async function remove(item) {
  if (busy.value || !window.confirm(`删除“${item.name}”？不会改变系统蓝牙配对或风扇的开关状态。`)) return
  busy.value = true
  error.value = ''
  try {
    await deleteBluetoothDevice(item.id)
    await load()
    notify('蓝牙设备已删除')
  } catch (err) {
    showError(err)
  } finally {
    busy.value = false
  }
}

onMounted(load)
onBeforeUnmount(() => {
  disposed = true
  if (pairing.value?.state === 'pairing') {
    cancelBluetoothPairing(pairing.value.id).catch(err => console.error('取消蓝牙配对失败', err))
  }
})
</script>

<template>
  <div class="sensor-page">
    <section class="panel-card">
      <div class="panel-card__head">
        <div>
          <h2>蓝牙设备</h2>
          <p class="muted">使用运行面板的机器的蓝牙适配器。状态为上次读取结果。</p>
        </div>
        <div class="sensor-row__actions">
          <button class="btn btn--primary btn--sm" type="button" :disabled="busy" @click="scan">扫描蓝牙设备</button>
        </div>
      </div>
      <p v-if="error" class="settings-hint" role="alert">{{ error }}</p>
      <p v-if="!devices.length" class="muted">还没有添加蓝牙设备。</p>
      <div v-else class="sensor-list">
        <article v-for="item in devices" :key="item.id" class="sensor-row">
          <div class="sensor-row__main">
            <strong>{{ item.name }}</strong>
            <div class="sensor-row__meta">{{ typeName(item) }}<template v-if="item.serial"> · {{ item.serial }}</template></div>
            <div v-if="item.type === 'midea_ac'" class="sensor-row__meta">空调开关可能影响无法读取的高级设置</div>
            <div v-if="item.type && item.type !== 'midea_ac' && states[item.id]" class="sensor-row__meta">设备名称：{{ states[item.id].name }}</div>
          </div>
          <div class="sensor-row__reading">
            <template v-if="!item.type || item.type === 'midea_ac'">
              {{ typeof states[item.id]?.power !== 'boolean' ? '状态未知' : (states[item.id].power ? '已开启' : '已关闭') }}
              <span v-if="!item.type && states[item.id]?.speed_raw != null"> · 疑似速度字段：{{ states[item.id].speed_raw }}（档位未确认）</span>
            </template>
            <template v-else-if="!states[item.id]">状态未知</template>
            <template v-else>
              {{ states[item.id].connected ? '已连接' : '未连接' }}
              <span v-if="item.type === 'headphones'"> · 电量：{{ states[item.id].battery == null ? '不可用' : states[item.id].battery + '%' }}</span>
            </template>
          </div>
          <div class="sensor-row__actions">
            <button class="btn btn--ghost btn--sm" type="button" :disabled="busy" @click="status(item)">读取状态</button>
            <button v-if="!item.type || item.type === 'midea_ac'" class="btn btn--ghost btn--sm" type="button" :disabled="busy" @click="power(item, true)">开启</button>
            <button v-if="!item.type || item.type === 'midea_ac'" class="btn btn--ghost btn--sm" type="button" :disabled="busy" @click="power(item, false)">关闭</button>
            <button class="btn btn--danger-ghost btn--sm" type="button" :disabled="busy" @click="remove(item)">删除</button>
          </div>
        </article>
      </div>
    </section>

    <section v-if="scanned" class="panel-card">
      <h2>扫描结果</h2>
      <p class="muted">请确认设备属于你，并将需要配对的设备设为可发现状态。类型根据广播或设备类别识别，无法识别时显示未知类型。美的空调通过协议握手验证，不使用系统配对。</p>
      <p v-if="!candidates.length" class="muted">未发现尚未添加的设备，请确认设备可发现且距离足够近后重试。</p>
      <div v-else class="sensor-list">
        <article v-for="item in candidates" :key="item.id" class="sensor-row">
          <div class="sensor-row__main">
            <strong>{{ item.serial || item.name }}</strong>
            <div class="sensor-row__meta">{{ typeName(item) }} · {{ item.serial ? '信号 ' + item.rssi + ' dBm' : (item.mac || item.address) }}</div>
            <p v-if="item.unsupported" class="muted">此系统暂不支持从面板主动配对此 BLE 设备。</p>
            <label class="field bluetooth-name">
              设备名称
              <input v-model="names[item.id]" maxlength="32" :disabled="busy" />
            </label>
          </div>
          <button class="btn btn--primary btn--sm" type="button" :disabled="busy || item.unsupported || devices.some(device => device.id === item.id)" @click="add(item)">
            {{ devices.some(device => device.id === item.id) ? '已添加' : (item.unsupported ? '暂不支持配对' : (item.serial ? '验证并添加' : '配对并添加')) }}
          </button>
        </article>
      </div>
    </section>
    <section v-if="pairing" class="panel-card" aria-live="polite">
      <h2>正在配对 {{ pairing.device.name }}</h2>
      <p v-if="!pairing.prompt">等待设备响应，请在设备上确认配对请求。</p>
      <template v-else-if="pairing.prompt.kind === 'confirm'">
        <p>请核对另一台设备上显示的配对码：<strong>{{ pairing.prompt.passkey }}</strong></p>
        <button class="btn btn--primary btn--sm" :disabled="replying" @click="replyPairing('accept')">配对码一致</button>
        <button class="btn btn--ghost btn--sm" :disabled="replying" @click="replyPairing('reject')">不一致，拒绝</button>
      </template>
      <template v-else-if="pairing.prompt.kind === 'authorize'">
        <p>确认允许此设备配对？</p>
        <button class="btn btn--primary btn--sm" :disabled="replying" @click="replyPairing('accept')">允许</button>
        <button class="btn btn--ghost btn--sm" :disabled="replying" @click="replyPairing('reject')">拒绝</button>
      </template>
      <template v-else-if="pairing.prompt.kind === 'pin' || pairing.prompt.kind === 'passkey'">
        <label class="field bluetooth-name">输入设备上的配对码
          <input v-model="pairInput" :maxlength="pairing.prompt.kind === 'pin' ? 16 : 6" />
        </label>
        <button class="btn btn--primary btn--sm" :disabled="replying || !pairInput" @click="replyPairing(pairInput)">确认</button>
        <button class="btn btn--ghost btn--sm" :disabled="replying" @click="replyPairing('reject')">拒绝</button>
      </template>
      <p v-else>请在设备上输入配对码：<strong>{{ pairing.prompt.passkey }}</strong></p>
      <button class="btn btn--danger-ghost btn--sm" @click="cancelPairing">取消配对</button>
    </section>
  </div>
</template>
