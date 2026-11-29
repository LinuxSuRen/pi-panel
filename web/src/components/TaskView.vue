<script setup>
import { computed, onMounted, reactive, ref } from 'vue'
import { createTask, deleteTask, getTasks, setTaskEnabled } from '../api'
import { notify } from '../toast'

const props = defineProps({
  gpios: { type: Array, default: () => [] }
})
const emit = defineEmits(['auth-error'])

const weekdays = [
  { value: 1, label: '周一' },
  { value: 2, label: '周二' },
  { value: 3, label: '周三' },
  { value: 4, label: '周四' },
  { value: 5, label: '周五' },
  { value: 6, label: '周六' },
  { value: 0, label: '周日' }
]

const loading = ref(true)
const saving = ref(false)
const loadError = ref('')
const formError = ref('')
const tasks = ref([])
const busy = ref({})
const form = reactive({
  pin: '',
  action: 'on',
  repeat: 'daily',
  at: '',
  time: '',
  weekdays: []
})

const scheduledTasks = computed(() => tasks.value.filter(task => !task.temporary))

function pinLabel(pin) {
  const gpio = props.gpios.find(item => item.pin === pin)
  return gpio ? gpio.alias || `GPIO ${gpio.pin}` : `GPIO ${pin}`
}

function repeatLabel(value) {
  if (value.repeat === 'once') return `${formatDateTime(value.at)} 执行一次`
  if (value.repeat === 'daily') return `每天 ${value.time}`
  const days = weekdays
    .filter(day => (value.weekdays || []).includes(day.value))
    .map(day => day.label)
    .join('、')
  return `每周 ${days} ${value.time}`
}

function formatDateTime(value) {
  if (!value) return ''
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleString('zh-CN', {
    year: 'numeric', month: '2-digit', day: '2-digit',
    hour: '2-digit', minute: '2-digit', hour12: false
  })
}

function handleError(error) {
  emit('auth-error', error)
  if (error.code === 'unauthorized' || error.code === 'password_change_required') return true
  notify(error.message, 'error')
  return false
}

async function loadTasks() {
  loading.value = true
  loadError.value = ''
  try {
    tasks.value = await getTasks()
  } catch (error) {
    if (!handleError(error)) loadError.value = error.message
  } finally {
    loading.value = false
  }
}

onMounted(loadTasks)

async function submit() {
  if (saving.value) return
  formError.value = ''
  const pin = Number(form.pin)
  if (!pin) {
    formError.value = '请选择引脚'
    return
  }
  const payload = {
    pin,
    action: form.action,
    repeat: form.repeat
  }
  if (form.repeat === 'once') {
    if (!form.at || Number.isNaN(new Date(form.at).getTime()) || new Date(form.at) <= new Date()) {
      formError.value = '请选择将来的执行时间'
      return
    }
    payload.at = new Date(form.at).toISOString()
  } else {
    if (!form.time) {
      formError.value = '请选择执行时间'
      return
    }
    payload.time = form.time
    if (form.repeat === 'weekly') {
      if (!form.weekdays.length) {
        formError.value = '请至少选择一个星期几'
        return
      }
      payload.weekdays = [...form.weekdays]
    }
  }

  saving.value = true
  try {
    const created = await createTask(payload)
    tasks.value = [...tasks.value, created]
    notify('定时任务已创建')
  } catch (error) {
    if (!handleError(error)) formError.value = error.message
  } finally {
    saving.value = false
  }
}

async function toggleTask(value) {
  if (busy.value[value.id]) return
  busy.value = { ...busy.value, [value.id]: true }
  try {
    const updated = await setTaskEnabled(value.id, !value.enabled)
    tasks.value = tasks.value.map(item => (item.id === updated.id ? updated : item))
    notify(updated.enabled ? '定时任务已启用' : '定时任务已暂停')
  } catch (error) {
    handleError(error)
  } finally {
    const rest = { ...busy.value }
    delete rest[value.id]
    busy.value = rest
  }
}

async function removeTask(value) {
  if (busy.value[value.id]) return
  busy.value = { ...busy.value, [value.id]: true }
  try {
    await deleteTask(value.id)
    tasks.value = tasks.value.filter(item => item.id !== value.id)
    notify('定时任务已删除')
  } catch (error) {
    handleError(error)
  } finally {
    const rest = { ...busy.value }
    delete rest[value.id]
    busy.value = rest
  }
}
</script>

<template>
  <div class="tasks-page">
    <section class="panel-card">
      <div class="panel-card__head">
        <div>
          <h2>新建定时任务</h2>
          <p class="muted">时间按面板所在时区执行；一次性任务使用浏览器本地时间填写。</p>
        </div>
      </div>

      <form class="task-form" @submit.prevent="submit">
        <div class="form-grid">
          <label class="field">
            <span>引脚</span>
            <select v-model.number="form.pin" required>
              <option value="" disabled>请选择引脚</option>
              <option v-for="gpio in gpios" :key="gpio.pin" :value="gpio.pin">
                {{ gpio.alias || `GPIO ${gpio.pin}` }}
              </option>
            </select>
          </label>

          <label class="field">
            <span>动作</span>
            <select v-model="form.action">
              <option value="on">打开设备</option>
              <option value="off">关闭设备</option>
            </select>
          </label>

          <label class="field">
            <span>重复方式</span>
            <select v-model="form.repeat">
              <option value="once">一次性</option>
              <option value="daily">每天</option>
              <option value="weekly">每周</option>
            </select>
          </label>

          <label v-if="form.repeat === 'once'" class="field">
            <span>执行时间</span>
            <input v-model="form.at" type="datetime-local" required />
          </label>
          <label v-else class="field">
            <span>执行时间</span>
            <input v-model="form.time" type="time" required />
          </label>
        </div>

        <fieldset v-if="form.repeat === 'weekly'" class="weekdays">
          <legend>重复日期</legend>
          <label v-for="day in weekdays" :key="day.value" class="weekday">
            <input v-model.number="form.weekdays" type="checkbox" :value="day.value" :aria-label="day.label" />
            <span>{{ day.label }}</span>
          </label>
        </fieldset>

        <p v-if="formError" class="form-error" role="alert">{{ formError }}</p>

        <div class="form-actions">
          <button class="btn btn--primary" type="submit" :disabled="saving">
            {{ saving ? '保存中…' : '创建任务' }}
          </button>
        </div>
      </form>
    </section>

    <section class="panel-card">
      <div class="panel-card__head">
        <div>
          <h2>定时任务</h2>
          <p class="muted">临时开启的自动关闭不计入这里。</p>
        </div>
        <button class="btn btn--ghost btn--sm" type="button" :disabled="loading" @click="loadTasks">
          刷新
        </button>
      </div>

      <p v-if="loading" class="muted">正在加载任务…</p>
      <p v-else-if="loadError" class="form-error" role="alert">{{ loadError }}</p>
      <p v-else-if="!scheduledTasks.length" class="state-panel state-panel--inline">
        还没有定时任务。
      </p>
      <div v-else class="task-list">
        <article v-for="value in scheduledTasks" :key="value.id" class="task-row" :class="{ 'task-row--off': !value.enabled }">
          <div class="task-row__main">
            <strong>{{ pinLabel(value.pin) }}</strong>
            <span class="task-row__action">{{ value.action === 'on' ? '开启' : '关闭' }}</span>
            <span class="task-row__repeat">{{ repeatLabel(value) }}</span>
          </div>
          <div class="task-row__meta">
            <span v-if="value.next_run">下次执行：{{ formatDateTime(value.next_run) }}</span>
            <span v-if="!value.enabled" class="task-row__paused">已暂停</span>
          </div>
          <div class="task-row__actions">
            <button class="btn btn--ghost btn--sm" type="button" :disabled="busy[value.id]" @click="toggleTask(value)">
              {{ value.enabled ? '暂停' : '启用' }}
            </button>
            <button class="btn btn--danger-ghost btn--sm" type="button" :disabled="busy[value.id]" @click="removeTask(value)">
              删除
            </button>
          </div>
        </article>
      </div>
    </section>
  </div>
</template>
