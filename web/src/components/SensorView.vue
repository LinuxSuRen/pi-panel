<script setup>
import { computed, reactive, ref } from 'vue'
import { createSensor, deleteSensor, updateSensor } from '../api'
import { notify } from '../toast'

const props = defineProps({
  payload: { type: Object, default: () => ({}) },
  gpios: { type: Array, default: () => [] }
})
const emit = defineEmits(['auth-error', 'reload'])

const dialog = ref(null)
const saving = ref(false)
const busy = ref({})
const formError = ref('')
const editing = ref(null)
const form = reactive({
  name: '',
  type: 'ds18b20',
  pin: '',
  address: '',
  enabled: true
})

const sensors = computed(() => props.payload.sensors || [])
const types = computed(() => props.payload.types || [])
const discovered = computed(() => props.payload.discovered || [])
const oneWire = computed(() => props.payload.one_wire || {})

function handleError(error) {
  emit('auth-error', error)
  if (error.code === 'unauthorized' || error.code === 'password_change_required') return true
  notify(error.message, 'error')
  return false
}

function modelLabel(value) {
  const found = types.value.find(item => item.type === value)
  return found ? found.label : String(value || '').toUpperCase()
}

function typeDescription() {
  const found = types.value.find(item => item.type === form.type)
  return found ? found.description : ''
}

function readingLabel(item) {
  if (!item.enabled) return '已停用'
  if (item.reading && typeof item.reading.celsius === 'number') {
    return `${item.reading.celsius.toFixed(1)}°C`
  }
  return item.error || '等待读数'
}

function isErrorReading(item) {
  return item.enabled && !item.reading
}

function openCreate() {
  editing.value = null
  form.name = ''
  form.type = types.value[0] ? types.value[0].type : 'ds18b20'
  form.pin = props.gpios[0] ? props.gpios[0].pin : ''
  form.address = ''
  form.enabled = true
  formError.value = ''
  dialog.value.showModal()
}

function openEdit(item) {
  editing.value = item
  form.name = item.name
  form.type = item.type
  form.pin = item.pin
  form.address = item.address || ''
  form.enabled = Boolean(item.enabled)
  formError.value = ''
  dialog.value.showModal()
}

function closeDialog() {
  if (dialog.value) dialog.value.close()
}

function onBackdrop(event) {
  if (event.target === dialog.value) closeDialog()
}

function validate() {
  if (!form.name.trim()) return '请填写传感器名称'
  if (!form.type) return '请选择传感器型号'
  if (!form.pin) return '请选择连接的 GPIO 引脚'
  const address = form.address.trim().toLowerCase()
  if (address && !/^28-[0-9a-f]{12}$/.test(address)) {
    return '设备地址格式应为 28-xxxxxxxxxxxx'
  }
  return ''
}

async function save() {
  if (saving.value) return
  formError.value = validate()
  if (formError.value) return

  saving.value = true
  try {
    const payload = {
      name: form.name.trim(),
      type: form.type,
      pin: Number(form.pin),
      address: form.address.trim(),
      enabled: form.enabled
    }
    const wasEditing = Boolean(editing.value)
    const result = wasEditing
      ? await updateSensor(editing.value.id, payload)
      : await createSensor(payload)
    const state = result && result.one_wire
    if (state && state.error) {
      notify(`传感器已保存，但自动配置 1-Wire 失败：${state.error}`, 'error')
    } else if (state && state.reboot_required) {
      notify(`已自动启用 GPIO ${state.pin} 的 1-Wire，重启树莓派后生效`)
    } else {
      notify(wasEditing ? '传感器已更新' : '传感器已添加')
    }
    closeDialog()
    emit('reload')
  } catch (error) {
    if (!handleError(error)) formError.value = error.message
  } finally {
    saving.value = false
  }
}

async function toggleEnabled(item) {
  if (busy.value[item.id]) return
  busy.value = { ...busy.value, [item.id]: true }
  try {
    await updateSensor(item.id, { enabled: !item.enabled })
    notify(item.enabled ? '传感器已停用' : '传感器已启用')
    emit('reload')
  } catch (error) {
    handleError(error)
  } finally {
    const rest = { ...busy.value }
    delete rest[item.id]
    busy.value = rest
  }
}

async function remove(item) {
  if (busy.value[item.id]) return
  busy.value = { ...busy.value, [item.id]: true }
  try {
    await deleteSensor(item.id)
    notify('传感器已删除')
    emit('reload')
  } catch (error) {
    handleError(error)
  } finally {
    const rest = { ...busy.value }
    delete rest[item.id]
    busy.value = rest
  }
}
</script>

<template>
  <div class="sensor-page">
    <section class="panel-card">
      <div class="panel-card__head">
        <div>
          <h2>传感器管理</h2>
          <p class="muted">添加读数类传感器，选择型号与连接的 GPIO 引脚。</p>
        </div>
        <button class="btn btn--primary btn--sm" type="button" @click="openCreate">添加传感器</button>
      </div>

      <div v-if="oneWire.reboot_required" class="onewire-notice" role="status">
        <strong>需要重启树莓派</strong>
        <span>
          已自动写入 <code>dtoverlay=w1-gpio,gpiopin={{ oneWire.pin }}</code>
          <template v-if="oneWire.config_path"> 到 <code>{{ oneWire.config_path }}</code></template>。
          重启后 DS18B20 才能读数。
        </span>
      </div>

      <div v-if="!sensors.length" class="dashboard-empty">
        <p>还没有配置传感器。添加 DS18B20 时会自动启用 1-Wire（w1-gpio），重启后即可读数。</p>
      </div>
      <div v-else class="sensor-list">
        <article v-for="item in sensors" :key="item.id" class="sensor-row">
          <div class="sensor-row__main">
            <div class="sensor-row__head">
              <strong>{{ item.name }}</strong>
              <span class="sensor-row__tag">{{ modelLabel(item.type) }}</span>
              <span v-if="!item.enabled" class="sensor-row__tag sensor-row__tag--off">已停用</span>
            </div>
            <div class="sensor-row__meta">
              GPIO {{ item.pin }} · {{ item.address || '自动发现第一个设备' }}
            </div>
          </div>
          <div class="sensor-row__reading" :class="{ 'sensor-row__reading--error': isErrorReading(item) }">
            {{ readingLabel(item) }}
          </div>
          <div class="sensor-row__actions">
            <button
              class="btn btn--ghost btn--sm"
              type="button"
              :disabled="busy[item.id]"
              @click="toggleEnabled(item)"
            >
              {{ item.enabled ? '停用' : '启用' }}
            </button>
            <button class="btn btn--ghost btn--sm" type="button" @click="openEdit(item)">编辑</button>
            <button
              class="btn btn--danger-ghost btn--sm"
              type="button"
              :disabled="busy[item.id]"
              @click="remove(item)"
            >
              删除
            </button>
          </div>
        </article>
      </div>
    </section>

    <p class="settings-hint">
      添加或编辑 DS18B20 时，面板会自动把 <code>dtoverlay=w1-gpio,gpiopin=&lt;你的引脚&gt;</code>
      写入启动配置（先备份原文件），重启后生效；这需要面板服务有写 <code>/boot/firmware/config.txt</code> 的权限。
      面板只从 <code>/sys/bus/w1/devices/28-*/w1_slave</code> 读取温度，数据脚与 3.3V 之间仍需接 4.7kΩ 上拉电阻。
      若系统已发现多个 DS18B20，建议填写 28 开头的设备地址。
    </p>

    <p v-if="discovered.length" class="settings-hint">
      系统已发现：{{ discovered.map(item => `${item.address}（${item.celsius.toFixed(1)}°C）`).join('、') }}
    </p>

    <dialog ref="dialog" class="modal" @close="editing = null" @click="onBackdrop">
      <form class="modal__panel" @submit.prevent="save">
        <header class="modal__head">
          <h2>{{ editing ? '编辑传感器' : '添加传感器' }}</h2>
          <p>配置型号、GPIO 引脚与可选的设备地址。</p>
        </header>

        <label class="field">
          名称
          <input v-model="form.name" maxlength="32" placeholder="例如：环境温度" spellcheck="false" />
        </label>

        <label class="field">
          型号
          <select v-model="form.type">
            <option v-for="item in types" :key="item.type" :value="item.type">
              {{ item.label }}
            </option>
          </select>
        </label>
        <p class="field-hint">{{ typeDescription() || '当前仅支持 DS18B20 数字温度传感器。' }}</p>

        <label class="field">
          GPIO 引脚
          <select v-model.number="form.pin">
            <option v-for="gpio in gpios" :key="gpio.pin" :value="gpio.pin">
              GPIO {{ gpio.pin }}{{ gpio.alias ? ` · ${gpio.alias}` : '' }}
            </option>
          </select>
        </label>

        <label class="field">
          设备地址（可选）
          <input v-model="form.address" list="ds18b20-addresses" placeholder="28-0316a4b1c2d3" spellcheck="false" />
        </label>
        <datalist id="ds18b20-addresses">
          <option v-for="item in discovered" :key="item.address" :value="item.address">
            {{ item.celsius.toFixed(1) }}°C
          </option>
        </datalist>
        <p class="field-hint">留空时读取第一个发现的 DS18B20；多个传感器时请填写对应地址。</p>

        <label class="field field--check">
          <input v-model="form.enabled" type="checkbox" />
          <span>启用这个传感器</span>
        </label>

        <p v-if="formError" class="form-error" role="alert">{{ formError }}</p>

        <footer class="modal__foot">
          <span class="spacer"></span>
          <button class="btn btn--ghost" type="button" :disabled="saving" @click="closeDialog">取消</button>
          <button class="btn btn--primary" type="submit" :disabled="saving">
            {{ saving ? '保存中…' : '保存' }}
          </button>
        </footer>
      </form>
    </dialog>
  </div>
</template>
