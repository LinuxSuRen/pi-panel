const TIMEOUT_MS = 15000

const ERROR_MESSAGES = {
  unauthorized: '登录状态已失效，请重新登录',
  password_change_required: '请先修改初始密码',
  invalid_credentials: '用户名或密码不正确',
  too_many_attempts: '尝试次数过多，请 2 分钟后再试',
  invalid_request: '请求参数不正确',
  alias_conflict: '这个别名已被其他引脚使用',
  alias_invalid: '别名需为 1–32 个字符',
  pin_invalid: '引脚编号无效',
  weak_password: '新密码至少需要 10 个字符',
  same_password: '新密码不能与当前密码相同',
  gpio_unavailable: 'GPIO 操作失败，请检查服务端权限或引脚是否被占用',
  task_invalid: '定时任务参数不正确，请检查时间和重复方式',
  duration_invalid: '临时开启时长需要在 1 到 1440 分钟之间',
  settings_invalid: '系统设置参数不正确，请检查输入范围',
  sso_invalid: '统一身份认证配置不正确，请检查 Issuer、回调地址和客户端凭据',
  mcp_unavailable: 'MCP 已通过启动参数禁用，请修改启动参数并重启服务',
  sensor_invalid: '传感器配置不正确，请检查名称、型号和 GPIO 引脚',
  sensor_missing: '传感器不存在或已被删除',
  sensor_conflict: '传感器名称已被使用',
  bluetooth_unavailable: '服务端蓝牙不可用，请检查适配器、蓝牙服务和权限',
  bluetooth_not_found: '未找到设备，请重新扫描并确认设备可用',
  bluetooth_unsupported: '该蓝牙设备不支持此操作',
  bluetooth_unsafe_settings: '空调当前设置无法安全还原，未发送开关指令',
  bluetooth_conflict: '该蓝牙设备已添加',
  bluetooth_invalid: '蓝牙设备信息或名称不正确',
  bluetooth_pair_required: '请先在面板中完成蓝牙配对',
  bluetooth_pair_busy: '已有蓝牙配对正在进行',
  bluetooth_failed: '蓝牙操作失败，请确认设备可用并重试',
  xiaomi_not_logged_in: '请先扫描二维码登录小米账号',
  xiaomi_cloud_error: '小米云服务暂时不可用，请稍后重试',
  xiaomi_login_not_found: '登录会话已失效，请重新生成二维码',
  xiaomi_not_found: '小米蓝牙设备不存在或已被删除',
  xiaomi_unicast_missing: '该设备缺少 Mesh 地址，暂时无法控制',
  xiaomi_failed: '小米蓝牙操作失败，请稍后重试',
  mesh_unavailable: '蓝牙 Mesh 服务不可用，请检查服务端 bluetooth-mesh 服务',
  mesh_setup_requires_root: '面板没有 root 权限，无法自动安装；请复制提示中的命令手动执行',
  mesh_setup_unsupported: '当前系统不支持自动安装蓝牙 Mesh 服务，请按提示手动执行',
  mesh_setup_busy: '已有安装任务正在进行，请稍候',
  mesh_setup_crypto_blocked: '内核的 AF_ALG AEAD 被系统配置禁用，需要管理员确认后放行',
  mesh_control_failed: '设备控制失败，请确认设备在蓝牙 Mesh 网络内',
  not_found: '请求的资源不存在',
  forbidden_origin: '请求来源校验失败，请刷新页面后重试',
  internal: '服务内部错误，请稍后重试',
  network: '无法连接面板服务，请确认服务已启动',
  timeout: '请求超时，请检查网络后重试'
}

export class ApiError extends Error {
  constructor(code, status) {
    super(ERROR_MESSAGES[code] || '操作失败，请稍后重试')
    this.name = 'ApiError'
    this.code = code
    this.status = status
  }
}

async function request(path, { method = 'GET', body, timeout = TIMEOUT_MS, signal } = {}) {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), timeout)
  const abort = () => controller.abort()
  if (signal?.aborted) abort()
  else signal?.addEventListener('abort', abort, { once: true })
  let response
  try {
    response = await fetch(path, {
      method,
      credentials: 'same-origin',
      headers: body === undefined ? {} : { 'Content-Type': 'application/json' },
      body: body === undefined ? undefined : JSON.stringify(body),
      signal: controller.signal
    })
  } catch (error) {
    throw new ApiError(error.name === 'AbortError' ? 'timeout' : 'network')
  } finally {
    clearTimeout(timer)
    signal?.removeEventListener('abort', abort)
  }

  const text = await response.text()
  let payload = null
  if (text) {
    try {
      payload = JSON.parse(text)
    } catch {
      payload = null
    }
  }
  if (!response.ok) {
    const code = payload && payload.error && payload.error.code
    throw new ApiError(code || (response.status === 401 ? 'unauthorized' : 'internal'), response.status)
  }
  return payload ? payload.data : null
}

export function getBluetoothDevices() {
  return request('/api/bluetooth/devices')
}

export function getBluetoothVersion() {
  return request('/api/bluetooth/version')
}

export function scanBluetoothDevices() {
  return request('/api/bluetooth/scan', { method: 'POST', body: {}, timeout: 90000 })
}

export function discoverBluetoothDevices({ signal, includeAdded = false } = {}) {
  const query = includeAdded ? '?include_added=true' : ''
  return request(`/api/bluetooth/discover${query}`, { method: 'POST', body: {}, timeout: 90000, signal })
}

export function startBluetoothPairing(id, name) {
  return request('/api/bluetooth/pairings', { method: 'POST', body: { id, name } })
}

export function getBluetoothPairing(id) {
  return request(`/api/bluetooth/pairings/${encodeURIComponent(id)}`)
}

export function replyBluetoothPairing(id, promptId, value) {
  return request(`/api/bluetooth/pairings/${encodeURIComponent(id)}/reply`, {
    method: 'POST', body: { prompt_id: promptId, value }
  })
}

export function cancelBluetoothPairing(id) {
  return request(`/api/bluetooth/pairings/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export function addBluetoothDevice(id, name) {
  return request('/api/bluetooth/devices', { method: 'POST', body: { id, name }, timeout: 90000 })
}

export function deleteBluetoothDevice(id) {
  return request(`/api/bluetooth/devices/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export function getBluetoothStatus(id) {
  return request(`/api/bluetooth/devices/${encodeURIComponent(id)}/status`, { timeout: 90000 })
}

export function setBluetoothPower(id, power) {
  return request(`/api/bluetooth/devices/${encodeURIComponent(id)}/power`, {
    method: 'PUT', body: { power }, timeout: 90000
  })
}

export function startXiaomiLogin() {
  return request('/api/xiaomi/login', { method: 'POST', body: {}, timeout: 60000 })
}

export function pollXiaomiLogin(id) {
  return request(`/api/xiaomi/login/${encodeURIComponent(id)}`, { timeout: 60000 })
}

export function listXiaomiDevices() {
  return request('/api/xiaomi/devices')
}

export function refreshXiaomiDevices() {
  return request('/api/xiaomi/devices/refresh', { method: 'POST', body: {}, timeout: 60000 })
}

export function setXiaomiPower(id, power) {
  return request(`/api/xiaomi/devices/${encodeURIComponent(id)}/power`, {
    method: 'PUT', body: { power }, timeout: 60000
  })
}

export function getXiaomiStatus() {
  return request('/api/xiaomi/status')
}

export function getMeshStatus({ signal } = {}) {
  return request('/api/bluetooth/mesh/status', { timeout: 30000, signal })
}

export function startMeshSetup() {
  return request('/api/bluetooth/mesh/setup', {
    method: 'POST', body: { confirm: true }, timeout: 30000
  })
}

export function login(username, password) {
  return request('/api/login', { method: 'POST', body: { username, password } })
}

export function logout() {
  return request('/api/logout', { method: 'POST', body: {} })
}

export function getMe() {
  return request('/api/me')
}

export function changePassword(currentPassword, newPassword) {
  return request('/api/password', {
    method: 'PUT',
    body: { current_password: currentPassword, new_password: newPassword }
  })
}

export function getSystem() {
  return request('/api/system')
}

export function getDashboard() {
  return request('/api/dashboard')
}

export function getSSO() {
  return request('/api/sso')
}

export function getSettings() {
  return request('/api/settings')
}

export async function updateThermalProtection(config) {
  const payload = await request('/api/settings/thermal', {
    method: 'PUT',
    body: config
  })
  return payload ? payload.thermal : null
}

export async function updateSwitches(payload) {
  return request('/api/settings/switches', {
    method: 'PUT',
    body: JSON.stringify(payload),
  })
}

export async function listPendingSwitches() {
  const body = await request('/api/switches/pending')
  return body.pending || []
}

export async function confirmPendingSwitch(id) {
  const body = await request(`/api/switches/pending/${encodeURIComponent(id)}/confirm`, { method: 'POST' })
  return body.pending || []
}

export async function cancelPendingSwitch(id) {
  const body = await request(`/api/switches/pending/${encodeURIComponent(id)}`, { method: 'DELETE' })
  return body.pending || []
}

export async function updateMCP(enabled) {
  const payload = await request('/api/settings/mcp', {
    method: 'PUT',
    body: { enabled }
  })
  return payload.mcp
}

export async function updateSSO(config) {
  const payload = await request('/api/settings/sso', {
    method: 'PUT',
    body: config
  })
  return payload.sso
}

export function getMCPToken() {
  return request('/api/settings/mcp/token')
}

export function getMetrics() {
  return request('/api/metrics')
}

export function getSensors() {
  return request('/api/sensors')
}

export function createSensor(value) {
  return request('/api/sensors', { method: 'POST', body: value })
}

export function updateSensor(id, value) {
  return request(`/api/sensors/${encodeURIComponent(id)}`, {
    method: 'PUT',
    body: value
  })
}

export function deleteSensor(id) {
  return request(`/api/sensors/${encodeURIComponent(id)}`, { method: 'DELETE' })
}

export function getGPIOs() {
  return request('/api/gpios')
}

export function setPinConfig(pin, config) {
  return request(`/api/gpios/${encodeURIComponent(pin)}`, {
    method: 'PUT',
    body: config
  })
}

export function setLevel(pin, level) {
  return request(`/api/gpios/${encodeURIComponent(pin)}/level`, {
    method: 'PUT',
    body: { level }
  })
}

export function temporaryOn(pin, minutes) {
  return request(`/api/gpios/${encodeURIComponent(pin)}/temporary`, {
    method: 'POST',
    body: { minutes }
  })
}

export function getTasks() {
  return request('/api/tasks')
}

export function createTask(task) {
  return request('/api/tasks', { method: 'POST', body: task })
}

export function setTaskEnabled(id, enabled) {
  return request(`/api/tasks/${encodeURIComponent(id)}`, {
    method: 'PUT',
    body: { enabled }
  })
}

export function deleteTask(id) {
  return request(`/api/tasks/${encodeURIComponent(id)}`, { method: 'DELETE' })
}
