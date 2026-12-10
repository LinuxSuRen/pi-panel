<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, ref, watch } from 'vue'
import {
  addBluetoothDevice, deleteBluetoothDevice, getBluetoothDevices, getBluetoothVersion,
  getBluetoothStatus, discoverBluetoothDevices, setBluetoothPower, setBluetoothConnection,
  startBluetoothScan, heartbeatBluetoothScan,
  startBluetoothPairing, getBluetoothPairing, replyBluetoothPairing, cancelBluetoothPairing,
  ApiError
} from '../api'
import { notify } from '../toast'

const emit = defineEmits(['auth-error'])
const devices = ref([])
const bluetoothVersion = ref(null)
const bluetoothVersionError = ref('')
const candidates = ref([])
const showUnsupported = ref(true)
const showUnnamedTopology = ref(false)
const visibleCandidates = computed(() => showUnsupported.value
  ? candidates.value
  : candidates.value.filter(item => !item.unsupported))
const topologyDevices = computed(() => showUnnamedTopology.value
  ? candidates.value
  : candidates.value.filter(hasBluetoothName))
const unnamedTopologyCount = computed(() => candidates.value.filter(item => !hasBluetoothName(item)).length)
const states = ref({})
const busy = ref(false)
const scanned = ref(false)
const scanning = ref(false)
const topologyActive = ref(false)
const topologyScanning = ref(false)
const error = ref('')
const names = ref({})
const pairing = ref(null)
const pairInput = ref('')
const replying = ref(false)
const detailDialog = ref(null)
const pairingDialog = ref(null)
const selectedDevice = ref(null)
let disposed = false
let refreshTimer
let topologyTimer
let topologyController
let scanStream = null
let heartbeatTimer = null

watch(pairing, value => {
  nextTick(() => {
    const dialog = pairingDialog.value
    if (!dialog) return
    if (value && !dialog.open) dialog.showModal()
    else if (!value && dialog.open) dialog.close()
  })
})

function hasBluetoothName(item) {
  if (typeof item.name !== 'string') return false
  const name = item.name.trim()
  return name !== '' && name !== '未命名蓝牙设备'
}

async function connection(item, connected) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await setBluetoothConnection(item.id, connected)
    states.value = {
      ...states.value,
      [item.id]: { ...(states.value[item.id] || {}), connected: result.connected }
    }
    notify(result.connected ? '蓝牙设备已连接' : '蓝牙设备已断开')
  } catch (err) {
    showError(err)
  } finally {
    busy.value = false
  }
}

function numericRSSI(item) {
  const rssi = Number(item.rssi)
  return item.rssi != null && item.rssi !== '' && Number.isFinite(rssi) && rssi !== 0 ? rssi : null
}

const topologyLayout = computed(() => {
  const grouped = new Map()
  for (const device of topologyDevices.value) {
    const rssi = numericRSSI(device)
    const known = rssi !== null
    const bucket = known ? Math.round(rssi / 10) * 10 : null
    const key = known ? String(bucket) : 'unknown'
    if (!grouped.has(key)) grouped.set(key, { bucket, items: [], unknown: !known })
    grouped.get(key).items.push(device)
  }

  const knownGroups = [...grouped.values()]
    .filter(group => !group.unknown)
    .sort((a, b) => b.bucket - a.bucket)
  const groups = [...knownGroups, ...[...grouped.values()].filter(group => group.unknown)]
  const knownCount = knownGroups.length
  const rings = groups.map((group, ringIndex) => {
    const radius = group.unknown
      ? 270
      : knownCount === 1 ? 145 : 65 + ringIndex * (165 / (knownCount - 1))
    return {
      key: group.unknown ? 'unknown' : String(group.bucket),
      label: group.unknown ? '信号未知' : `约 ${group.bucket} dBm`,
      radius,
      points: group.items.map((device, index) => {
        const angle = -Math.PI / 2 + (2 * Math.PI * index) / group.items.length
        return {
          device,
          x: 380 + Math.cos(angle) * radius,
          y: 320 + Math.sin(angle) * radius
        }
      })
    }
  })
  return { rings, points: rings.flatMap(ring => ring.points) }
})

const typeNames = {
  midea_ac: '美的空调', headphones: '耳机', phone: '手机', computer: '电脑',
  network: '网络设备', audio: '音频设备', peripheral: '外设', imaging: '影像设备',
  wearable: '穿戴设备', toy: '玩具', health: '健康设备', xiaomi_battery: '小米电池',
  unknown: '未知类型'
}

function typeName(item) {
  return item.type ? (typeNames[item.type] || '未知类型') : '美的风扇'
}

function profileConfidenceName(confidence) {
  if (confidence === 'name_match') return '名称匹配（未验证设备真伪）'
  if (confidence === 'vendor_beacon') return '厂商广播识别（未验证设备真伪）'
  return '推测，建议核实'
}

function topologyName(item) {
  const name = topologyDeviceLabel(item)
  const characters = [...name]
  return characters.length > 16 ? `${characters.slice(0, 15).join('')}…` : name
}

function topologyDeviceLabel(item) {
  return hasBluetoothName(item) ? item.name : item.serial || item.mac || item.address || item.id || '蓝牙设备'
}

const deviceDetails = computed(() => {
  const item = selectedDevice.value
  if (!item) return []

  const labels = {
    id: '设备 ID',
    name: '设备名称',
    address: '设备地址',
    mac: 'MAC 地址',
    serial: '序列号',
    type: '设备类型',
    transport: '传输方式',
    firmware_version: '设备固件版本',
    rssi: '信号强度',
    paired: '配对状态',
    unsupported: '暂不支持配对',
    connected: '连接状态',
    battery: '电量',
    power: '电源状态',
    present: '在场状态',
    speed_raw: '疑似速度字段'
  }
  const rows = []
  const seen = new Set()
  const add = (key, value, label = labels[key] || key) => {
    if (value === undefined || value === '' || seen.has(label)) return
    seen.add(label)
    rows.push({ key: `${rows.length}-${key}`, label, value: formatDetailValue(key, value, item) })
  }
  if (item.type === 'xiaomi_battery') {
    add('serial', item.serial, '产品 ID')
  }

  for (const [key, value] of Object.entries(item)) {
    if (key === 'last_status' || key === 'status_error' || key === 'status_pending' || key === 'device_profile') continue
    if (item.type === 'xiaomi_battery' && key === 'serial') continue
    add(key, value)
  }

  const profile = item.device_profile
  if (profile) {
    add('profile_product', profile.product, '数据库识别')
    add('profile_vendor', profile.vendor, '可能厂商')
    add('profile_category', profile.category, '可能设备类型')
    add('profile_protocol', profile.protocol, '公开规格')
    add('profile_confidence', profile.confidence, '识别可信度')
    add('profile_summary', profile.summary, '识别依据')
  }

  const reading = states.value[item.id] || item.last_status || {}
  const status = reading.classic_status || reading
  for (const [key, value] of Object.entries(status)) {
    if (key === 'device' || key === 'classic_status') continue
    add(key, value, key === 'name' ? '系统报告名称' : labels[key] || `状态：${key}`)
  }
  if (!item.firmware_version && !status.firmware_version) add('firmware_version', '系统未提供')
  if (item.status_pending) add('status_pending', true, '状态读取')
  if (item.status_error) add('status_error', item.status_error, '状态错误')
  if (!Object.keys(status).length && !item.status_pending && !item.status_error) {
    add('status', '尚无状态数据', '设备状态')
  }
  return rows
})

function formatDetailValue(key, value, item) {
  if (value === null) return '未知'
  if (key === 'type') return `${typeName(item)}（${value || '默认类型'}）`
  if (key === 'rssi') return numericRSSI(item) === null ? '系统未提供' : `${value} dBm`
  if (key === 'profile_confidence') return profileConfidenceName(value)
  if (key === 'battery') return `${value}%`
  if (key === 'paired' || key === 'connected') return value ? '是' : '否'
  if (key === 'unsupported') return value ? '是' : '否'
  if (key === 'power') return value ? '已开启' : '已关闭'
  if (key === 'present') return value ? '在场广播中' : '已离场（未发现广播）'
  if (typeof value === 'object') return JSON.stringify(value)
  return String(value)
}

async function showDetails(item) {
  selectedDevice.value = { ...item }
  await nextTick()
  if (detailDialog.value && !detailDialog.value.open) detailDialog.value.showModal()
}

const selectedIsAdded = computed(() => {
  const item = selectedDevice.value
  return !!item && devices.value.some(device => device.id === item.id)
})

const canAddSelected = computed(() => {
  const item = selectedDevice.value
  if (!item || selectedIsAdded.value) return false
  if (item.unsupported) return false
  return candidates.value.some(candidate => candidate.id === item.id)
})

const addSelectedLabel = computed(() => {
  const item = selectedDevice.value
  if (!item) return '添加到当前工具'
  if (item.type === 'xiaomi_battery') return '添加到当前工具'
  if (item.serial) return '验证并添加到当前工具'
  return '配对并添加到当前工具'
})

async function addSelected() {
  const item = selectedDevice.value
  if (!item || busy.value) return
  if (!names.value[item.id]) {
    names.value = { ...names.value, [item.id]: item.name }
  }
  detailDialog.value?.close()
  await add(item)
}

function onDetailBackdrop(event) {
  if (event.target === detailDialog.value) detailDialog.value.close()
}

function showError(err) {
  emit('auth-error', err)
  if (err.code === 'unauthorized' || err.code === 'password_change_required') return
  error.value = err.message
  notify(err.message, 'error')
}

function updateReading(item, result, failed = false) {
  devices.value = devices.value.map(device => device.id === item.id
    ? { ...device, status_pending: false, status_error: failed ? '读取或控制失败' : '', last_status: result }
    : device)
}

async function load() {
  clearTimeout(refreshTimer)
  try {
    devices.value = await getBluetoothDevices()
    const next = { ...states.value }
    for (const item of devices.value) {
      if (item.last_status) next[item.id] = item.last_status
      else if (item.status_error) delete next[item.id]
    }
    states.value = next
    if (!disposed && devices.value.some(item => item.status_pending)) {
      refreshTimer = setTimeout(load, 2000)
    }
  } catch (err) {
    showError(err)
  }
}

async function loadBluetoothVersion() {
  try {
    const result = await getBluetoothVersion()
    bluetoothVersion.value = result?.version || null
    bluetoothVersionError.value = ''
  } catch (err) {
    emit('auth-error', err)
    if (err.code === 'unauthorized' || err.code === 'password_change_required') return
    bluetoothVersionError.value = '暂时无法读取'
  }
}

// startScan keeps a background scan session alive: the server scans
// continuously, streams every device as soon as it is observed and stops on
// its own once the page stops sending heartbeats.
async function startScan() {
  if (scanning.value || busy.value || topologyActive.value) return
  error.value = ''
  candidates.value = []
  names.value = {}
  scanned.value = true
  scanning.value = true
  try {
    await startBluetoothScan()
  } catch (err) {
    scanning.value = false
    scanned.value = false
    showError(err)
    return
  }
  openScanStream()
  heartbeatTimer = setInterval(() => {
    heartbeatBluetoothScan().catch(err => {
      if (err.code === 'unauthorized' || err.code === 'password_change_required') {
        emit('auth-error', err)
        stopScan()
      }
    })
  }, 3000)
}

function openScanStream() {
  scanStream?.close()
  scanStream = new EventSource('/api/bluetooth/scan/stream')
  scanStream.addEventListener('snapshot', event => {
    const payload = JSON.parse(event.data)
    candidates.value = payload.devices || []
    for (const item of candidates.value) {
      if (names.value[item.id] == null) names.value = { ...names.value, [item.id]: item.name }
    }
    if (!payload.active) stopScan()
  })
  scanStream.addEventListener('device', event => {
    const device = JSON.parse(event.data).device
    if (candidates.value.some(item => item.id === device.id)) {
      candidates.value = candidates.value.map(item => item.id === device.id ? device : item)
    } else {
      candidates.value = [...candidates.value, device]
      if (names.value[device.id] == null) {
        names.value = { ...names.value, [device.id]: device.name }
      }
    }
  })
  scanStream.addEventListener('removed', event => {
    const id = JSON.parse(event.data).id
    candidates.value = candidates.value.filter(item => item.id !== id)
  })
  scanStream.addEventListener('failure', event => {
    const payload = JSON.parse(event.data)
    showError(new ApiError(payload.code))
  })
  scanStream.addEventListener('stopped', () => stopScan())
}

function stopScan() {
  scanning.value = false
  if (heartbeatTimer) {
    clearInterval(heartbeatTimer)
    heartbeatTimer = null
  }
  scanStream?.close()
  scanStream = null
}

async function refreshTopology() {
  if (!topologyActive.value || disposed) return
  const controller = new AbortController()
  topologyController = controller
  topologyScanning.value = true
  try {
    const found = await discoverBluetoothDevices({ signal: controller.signal, includeAdded: true })
    if (topologyActive.value && !controller.signal.aborted) {
      candidates.value = found
      scanned.value = true
      names.value = { ...names.value, ...Object.fromEntries(found.map(item => [item.id, item.name])) }
    }
  } catch (err) {
    if (topologyActive.value && !controller.signal.aborted) {
      showError(err)
      stopTopology()
    }
  } finally {
    if (topologyController === controller) {
      topologyController = null
      topologyScanning.value = false
    }
    if (topologyActive.value && !disposed) {
      topologyTimer = setTimeout(refreshTopology, 3000)
    }
  }
}

function startTopology() {
  if (busy.value || topologyActive.value || scanning.value) return
  error.value = ''
  candidates.value = []
  scanned.value = true
  topologyActive.value = true
  void refreshTopology()
}

function stopTopology() {
  topologyActive.value = false
  clearTimeout(topologyTimer)
  topologyTimer = null
  topologyController?.abort()
  topologyController = null
  topologyScanning.value = false
}

async function add(item) {
  if (busy.value) return
  if (item.type && item.type !== 'midea_ac' && item.type !== 'xiaomi_battery') {
    await pair(item)
    return
  }
  busy.value = true
  error.value = ''
  try {
    const name = names.value[item.id] || item.name
    const result = await addBluetoothDevice(item.id, name)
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
      error.value = pairingFailureMessage(pairing.value.error)
      notify(error.value, 'error')
    }
  } catch (err) {
    showError(err)
    if (pairing.value?.state === 'pairing') {
      cancelBluetoothPairing(pairing.value.id).catch(cancelError => console.error('取消蓝牙配对失败', cancelError))
    }
    pairing.value = null
  } finally {
    pairInput.value = ''
    busy.value = false
  }
}

function pairingFailureMessage(reason) {
  if (/authentication canceled/i.test(reason || '')) {
    return '设备取消了配对。请让 FreeClip 2 进入可发现的配对模式，并暂时断开它与其他设备的连接后重试。'
  }
  return reason ? `蓝牙配对失败：${reason}` : '蓝牙配对未完成，请确认设备处于配对模式后重试。'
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

function closePairing() {
  if (!pairing.value) return
  const active = pairing.value.state === 'pairing'
  const id = pairing.value.id
  pairing.value = null
  if (active) cancelBluetoothPairing(id).catch(showError)
}

function onPairingBackdrop(event) {
  if (event.target === pairingDialog.value) closePairing()
}

async function status(item) {
  if (busy.value) return
  busy.value = true
  error.value = ''
  try {
    const result = await getBluetoothStatus(item.id)
    states.value = { ...states.value, [item.id]: result }
    updateReading(item, result)
  } catch (err) {
    const next = { ...states.value }
    delete next[item.id]
    states.value = next
    updateReading(item, null, true)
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
    updateReading(item, result)
    notify(result.power ? '设备已开启' : '设备已关闭')
  } catch (err) {
    const next = { ...states.value }
    delete next[item.id]
    states.value = next
    updateReading(item, null, true)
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

onMounted(() => {
  load()
  loadBluetoothVersion()
})
onBeforeUnmount(() => {
  disposed = true
  clearTimeout(refreshTimer)
  stopScan()
  stopTopology()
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
          <p class="muted">本机适配器协议版本：{{ bluetoothVersionError || bluetoothVersion || '当前系统未提供' }}</p>
        </div>
        <div class="sensor-row__actions">
          <button class="btn btn--primary btn--sm" type="button" :disabled="busy || topologyActive" @click="scanning ? stopScan() : startScan()">
            {{ scanning ? '停止扫描' : '扫描蓝牙设备' }}
          </button>
          <button class="btn btn--ghost btn--sm" type="button" :disabled="busy || scanning" @click="startTopology">查看蓝牙拓扑</button>
        </div>
      </div>
      <p v-if="error" class="settings-hint" role="alert">{{ error }}</p>
      <p v-if="!devices.length" class="muted">还没有添加蓝牙设备。</p>
      <div v-else class="sensor-list">
        <article v-for="item in devices" :key="item.id" class="sensor-row">
          <div class="sensor-row__main">
            <strong><button class="bluetooth-device-name" type="button" @click="showDetails(item)">{{ item.name }}</button></strong>
            <div class="sensor-row__meta">{{ typeName(item) }}<template v-if="item.serial"> · {{ item.serial }}</template></div>
            <div class="sensor-row__meta">设备固件版本：{{ states[item.id]?.firmware_version || item.firmware_version || '系统未提供' }}</div>
            <div v-if="item.type === 'midea_ac'" class="sensor-row__meta">空调开关可能影响无法读取的高级设置</div>
            <div v-if="item.type === 'xiaomi_battery'" class="sensor-row__meta">电池设备仅广播在场状态，不支持远程开关机</div>
            <div v-if="item.type && item.type !== 'midea_ac' && states[item.id]" class="sensor-row__meta">设备名称：{{ states[item.id].name }}</div>
          </div>
          <div class="sensor-row__reading">
            <template v-if="item.status_pending">正在读取状态</template>
            <template v-else-if="item.status_error">{{ item.status_error }}，状态未知</template>
            <template v-else-if="!item.type || item.type === 'midea_ac'">
              {{ typeof states[item.id]?.power !== 'boolean' ? '状态未知' : (states[item.id].power ? '已开启' : '已关闭') }}
              <span v-if="!item.type && states[item.id]?.speed_raw != null"> · 疑似速度字段：{{ states[item.id].speed_raw }}（档位未确认）</span>
            </template>
            <template v-else-if="item.type === 'xiaomi_battery'">
              {{ typeof states[item.id]?.present !== 'boolean' ? '状态未知' : (states[item.id].present ? '在场广播中' : '已离场（未发现广播）') }}
            </template>
            <template v-else-if="!states[item.id]">状态未知</template>
            <template v-else>
              {{ states[item.id].connected ? '已连接' : '未连接' }}
              <span v-if="item.type === 'headphones'"> · 电量：{{ states[item.id].battery == null ? '不可用' : states[item.id].battery + '%' }}</span>
            </template>
          </div>
          <div class="sensor-row__actions">
            <button class="btn btn--ghost btn--sm" type="button" :disabled="busy" @click="status(item)">读取状态</button>
            <button
              v-if="item.type === 'headphones' || item.type === 'audio'"
              class="btn btn--ghost btn--sm"
              type="button"
              :disabled="busy"
              @click="connection(item, !states[item.id]?.connected)"
            >{{ states[item.id]?.connected ? '断开' : '连接' }}</button>
            <button v-if="!item.type || item.type === 'midea_ac'" class="btn btn--ghost btn--sm" type="button" :disabled="busy" @click="power(item, true)">开启</button>
            <button v-if="!item.type || item.type === 'midea_ac'" class="btn btn--ghost btn--sm" type="button" :disabled="busy" @click="power(item, false)">关闭</button>
            <button class="btn btn--danger-ghost btn--sm" type="button" :disabled="busy" @click="remove(item)">删除</button>
          </div>
        </article>
      </div>
    </section>

    <section v-if="topologyActive" class="panel-card">
      <div class="panel-card__head">
        <div>
          <h2>蓝牙拓扑</h2>
          <p class="muted">按约 10 dBm 信号区间分组，信号越强越靠近圆心；信号未知的设备位于最外环。点击设备查看详情。</p>
        </div>
        <button class="btn btn--ghost btn--sm" type="button" @click="stopTopology">关闭拓扑</button>
      </div>
      <p class="muted" role="status">
        {{ topologyScanning ? '正在扫描蓝牙设备…' : '扫描完成后每 3 秒自动刷新；实际间隔还取决于系统扫描耗时。' }}
      </p>
      <label class="field field--check">
        <input v-model="showUnnamedTopology" type="checkbox" />
        <span>显示未命名设备</span>
      </label>
      <p v-if="!candidates.length" class="muted">暂未发现设备，正在等待扫描结果。</p>
      <p v-else-if="!topologyDevices.length" class="muted">发现 {{ unnamedTopologyCount }} 台未命名设备，默认隐藏；开启上方开关后可查看。</p>
      <div v-else class="bluetooth-topology">
        <svg class="bluetooth-topology__svg" viewBox="0 0 760 640" role="img" aria-label="蓝牙设备信号拓扑图">
          <g v-for="ring in topologyLayout.rings" :key="ring.key">
            <circle class="bluetooth-topology__ring" cx="380" cy="320" :r="ring.radius" />
            <text class="bluetooth-topology__ring-label" x="380" :y="320 - ring.radius - 8" text-anchor="middle">{{ ring.label }}</text>
          </g>
          <g
            v-for="point in topologyLayout.points"
            :key="point.device.id"
            class="bluetooth-topology__point"
            role="button"
            tabindex="0"
            :aria-label="`查看 ${topologyDeviceLabel(point.device)} 的详情`"
            @click="showDetails(point.device)"
            @keydown.enter.prevent="showDetails(point.device)"
            @keydown.space.prevent="showDetails(point.device)"
          >
            <title>{{ topologyDeviceLabel(point.device) }} · {{ numericRSSI(point.device) === null ? '信号未知' : `${point.device.rssi} dBm` }}</title>
            <circle class="bluetooth-topology__dot" :cx="point.x" :cy="point.y" r="6" />
            <text class="bluetooth-topology__name" :x="point.x" :y="point.y + 22" text-anchor="middle">{{ topologyName(point.device) }}</text>
          </g>
        </svg>
      </div>
    </section>
    <section v-else-if="scanned" class="panel-card">
      <h2>扫描结果</h2>
      <p class="muted" role="status">
        <template v-if="scanning">正在连续扫描，发现设备即显示；已发现 {{ visibleCandidates.length }} 台。点击「停止扫描」或离开本页后，后端会自动停止扫描。</template>
        <template v-else>扫描已停止，以下为后端缓存的结果。</template>
      </p>
      <p class="muted">请确认设备属于你，并将需要配对的设备设为可发现状态。类型根据广播或设备类别识别，无法识别时显示未知类型。美的空调通过协议握手验证，不使用系统配对。</p>
      <label class="field field--check">
        <input v-model="showUnsupported" type="checkbox" />
        <span>显示不支持的设备</span>
      </label>
      <p v-if="!candidates.length" class="muted">未发现尚未添加的设备，请确认设备可发现且距离足够近后重试。</p>
      <p v-else-if="!visibleCandidates.length" class="muted">没有可显示的设备，可选择显示不支持的设备。</p>
      <div v-else class="sensor-list">
        <article v-for="item in visibleCandidates" :key="item.id" class="sensor-row">
          <div class="sensor-row__main">
            <strong><button class="bluetooth-device-name" type="button" @click="showDetails(item)">{{ item.serial || item.name }}</button></strong>
            <div class="sensor-row__meta">{{ typeName(item) }} · {{ item.serial ? (numericRSSI(item) === null ? '信号未知' : '信号 ' + item.rssi + ' dBm') : (item.mac || item.address) }}</div>
            <div v-if="item.device_profile" class="sensor-row__meta bluetooth-profile">{{ item.device_profile.product }} · {{ profileConfidenceName(item.device_profile.confidence) }}</div>
            <div class="sensor-row__meta">设备固件版本：{{ item.firmware_version || '系统未提供' }}</div>
            <p v-if="item.unsupported" class="muted">此系统暂不支持从面板主动配对此 BLE 设备。</p>
            <label class="field bluetooth-name">
              设备名称
              <input v-model="names[item.id]" maxlength="32" :disabled="busy" />
            </label>
          </div>
          <button class="btn btn--primary btn--sm" type="button" :disabled="busy || item.unsupported || devices.some(device => device.id === item.id)" @click="add(item)">
            {{ devices.some(device => device.id === item.id) ? '已添加' : (item.unsupported ? '暂不支持配对' : (item.type === 'xiaomi_battery' ? '添加' : (item.serial ? '验证并添加' : '配对并添加'))) }}
          </button>
        </article>
      </div>
    </section>
    <dialog
      ref="pairingDialog"
      class="modal"
      aria-live="polite"
      @cancel.prevent="closePairing"
      @click="onPairingBackdrop"
    >
      <div v-if="pairing" class="modal__panel">
        <header class="modal__head">
          <h2>{{ pairing.state === 'complete' ? '配对完成' : (pairing.state === 'failed' ? '配对失败' : `正在配对 ${pairing.device.name}`) }}</h2>
          <p>{{ pairing.device.name }}</p>
        </header>
        <p v-if="pairing.state === 'complete'">设备已配对并添加到蓝牙设备列表。连接音频请在列表中点击「连接」。</p>
        <p v-else-if="pairing.state === 'failed'" class="settings-hint" role="alert">{{ pairingFailureMessage(pairing.error) }}</p>
        <p v-else-if="!pairing.prompt">等待设备响应，请确认耳机处于蓝牙配对模式。</p>
        <template v-else-if="pairing.prompt.kind === 'confirm'">
          <p>请核对另一台设备上显示的配对码：<strong>{{ pairing.prompt.passkey }}</strong></p>
          <div class="sensor-row__actions">
            <button class="btn btn--primary btn--sm" :disabled="replying" @click="replyPairing('accept')">配对码一致</button>
            <button class="btn btn--ghost btn--sm" :disabled="replying" @click="replyPairing('reject')">不一致，拒绝</button>
          </div>
        </template>
        <template v-else-if="pairing.prompt.kind === 'authorize'">
          <p>确认允许此设备配对？</p>
          <div class="sensor-row__actions">
            <button class="btn btn--primary btn--sm" :disabled="replying" @click="replyPairing('accept')">允许</button>
            <button class="btn btn--ghost btn--sm" :disabled="replying" @click="replyPairing('reject')">拒绝</button>
          </div>
        </template>
        <template v-else-if="pairing.prompt.kind === 'pin' || pairing.prompt.kind === 'passkey'">
          <label class="field bluetooth-name">输入设备上的配对码
            <input v-model="pairInput" :maxlength="pairing.prompt.kind === 'pin' ? 16 : 6" />
          </label>
          <div class="sensor-row__actions">
            <button class="btn btn--primary btn--sm" :disabled="replying || !pairInput" @click="replyPairing(pairInput)">确认</button>
            <button class="btn btn--ghost btn--sm" :disabled="replying" @click="replyPairing('reject')">拒绝</button>
          </div>
        </template>
        <p v-else>请在设备上输入配对码：<strong>{{ pairing.prompt.passkey }}</strong></p>
        <footer class="modal__foot">
          <span class="spacer"></span>
          <button
            v-if="pairing.state === 'pairing'"
            class="btn btn--danger-ghost btn--sm"
            type="button"
            @click="closePairing"
          >取消配对</button>
          <button v-else class="btn btn--ghost btn--sm" type="button" @click="closePairing">关闭</button>
        </footer>
      </div>
    </dialog>

    <dialog ref="detailDialog" class="modal modal--wide" @close="selectedDevice = null" @click="onDetailBackdrop">
      <div class="modal__panel">
        <header class="modal__head">
          <h2>设备详情</h2>
          <p>{{ selectedDevice?.name || '蓝牙设备' }}</p>
        </header>
        <dl class="bluetooth-details">
          <template v-for="row in deviceDetails" :key="row.key">
            <dt>{{ row.label }}</dt>
            <dd>{{ row.value }}</dd>
          </template>
        </dl>
        <div v-if="selectedDevice?.device_profile?.sources?.length" class="bluetooth-profile-sources">
          <strong>识别来源</strong>
          <a
            v-for="source in selectedDevice.device_profile.sources"
            :key="source.url"
            :href="source.url"
            target="_blank"
            rel="noopener noreferrer"
          >{{ source.label }}</a>
        </div>
        <label v-if="canAddSelected" class="field bluetooth-name">
          设备名称
          <input v-model="names[selectedDevice.id]" maxlength="32" :disabled="busy" />
        </label>
        <footer class="modal__foot">
          <button v-if="canAddSelected" class="btn btn--primary" type="button" :disabled="busy" @click="addSelected">{{ addSelectedLabel }}</button>
          <span v-else-if="selectedIsAdded" class="muted">已添加到当前工具</span>
          <span class="spacer"></span>
          <button class="btn btn--ghost" type="button" @click="detailDialog.close()">关闭</button>
        </footer>
      </div>
    </dialog>
  </div>
</template>
