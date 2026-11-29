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

async function request(path, { method = 'GET', body } = {}) {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(), TIMEOUT_MS)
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

export function getGPIOs() {
  return request('/api/gpios')
}

export function setAlias(pin, alias) {
  return request(`/api/gpios/${encodeURIComponent(pin)}`, {
    method: 'PUT',
    body: { alias }
  })
}

export function setLevel(pin, level) {
  return request(`/api/gpios/${encodeURIComponent(pin)}/level`, {
    method: 'PUT',
    body: { level }
  })
}
