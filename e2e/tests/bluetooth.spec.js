import { expect, test } from '@playwright/test'

test('discovers, adds, controls and removes a Bluetooth fan', async ({ page }) => {
  const candidate = {
    id: '112233445566',
    name: '美的蓝牙风扇',
    serial: '12345678FA0001',
    address: 'test-address',
    mac: '112233445566',
    rssi: -60
  }
  let saved = false
  let power = false
  await page.route('**/api/**', async route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const method = request.method()
    let data
    if (path === '/api/dashboard/stream') return route.abort()
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/system') data = {}
    else if (path === '/api/gpios') data = []
    else if (path === '/api/sensors') data = { sensors: [] }
    else if (path === '/api/metrics') data = {}
    else if (path === '/api/dashboard') data = { bluetooth_switches: [] }
    else if (path === '/api/bluetooth/discover') data = [candidate]
    else if (path === '/api/bluetooth/devices' && method === 'GET') data = saved ? [candidate] : []
    else if (path === '/api/bluetooth/devices' && method === 'POST') {
      saved = true
      data = { device: candidate, power }
    } else if (path.endsWith('/power')) {
      power = request.postDataJSON().power
      data = { power }
    } else if (path.endsWith('/status')) data = { power, speed_raw: 1 }
    else if (path === `/api/bluetooth/devices/${candidate.id}` && method === 'DELETE') {
      saved = false
      return route.fulfill({ status: 204 })
    } else return route.fulfill({ status: 404, json: { error: { code: 'not_found' } } })
    return route.fulfill({ json: { data } })
  })

  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  const result = page.locator('article').filter({ hasText: candidate.serial })
  await expect(result).toBeVisible()
  await result.getByRole('button', { name: '验证并添加' }).click()
  const device = page.locator('article').filter({ hasText: candidate.serial })
  await expect(device.getByText('已关闭')).toBeVisible()
  await device.getByRole('button', { name: '读取状态' }).click()
  await expect(device).toContainText('疑似速度字段：1（档位未确认）')
  await device.getByRole('button', { name: '开启', exact: true }).click()
  await expect(device.getByText('已开启')).toBeVisible()
  page.once('dialog', dialog => dialog.accept())
  await device.getByRole('button', { name: '删除' }).click()
  await expect(page.getByText('还没有添加蓝牙设备。')).toBeVisible()
})

test('shows an explicit message when Bluetooth is unavailable', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 })
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/dashboard/stream') return route.abort()
    if (path === '/api/bluetooth/discover') {
      return route.fulfill({ status: 503, json: { error: { code: 'bluetooth_unavailable' } } })
    }
    const data = path === '/api/me' ? { username: 'admin', must_change_password: false }
      : path === '/api/gpios' || path === '/api/bluetooth/devices' ? []
        : {}
    return route.fulfill({ json: { data } })
  })
  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  await expect(page.getByRole('alert')).toContainText('服务端蓝牙不可用')
  expect(await page.evaluate(() => document.documentElement.scrollWidth)).toBeLessThanOrEqual(320)
})

test('confirms a pairing code and displays headset battery', async ({ page }) => {
  const candidate = {
    id: 'classic-010203040506', name: 'Headphones', address: '010203040506',
    mac: '010203040506', serial: '', type: 'headphones'
  }
  const status = { name: 'Headphones', connected: true, battery: 42 }
  let saved = false
  let confirmed = false
  await page.route('**/api/**', route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const method = request.method()
    if (path === '/api/dashboard/stream') return route.abort()
    let data
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/bluetooth/discover') data = saved ? [] : [candidate]
    else if (path === '/api/bluetooth/devices' && method === 'GET') data = saved ? [candidate] : []
    else if (path === '/api/bluetooth/pairings' && method === 'POST') {
      data = { id: 'test-pairing', state: 'pairing', device: candidate, prompt: null }
    } else if (path === '/api/bluetooth/pairings/test-pairing/reply') {
      expect(request.postDataJSON()).toEqual({ prompt_id: 1, value: 'accept' })
      confirmed = true
      saved = true
      return route.fulfill({ status: 204 })
    } else if (path === '/api/bluetooth/pairings/test-pairing') {
      data = confirmed
        ? { id: 'test-pairing', state: 'complete', device: candidate }
        : { id: 'test-pairing', state: 'pairing', device: candidate, prompt_id: 1, prompt: { kind: 'confirm', passkey: '012345' } }
    } else if (path.endsWith('/status')) data = status
    else data = {}
    return route.fulfill({ json: { data } })
  })
  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  await page.locator('article').filter({ hasText: 'Headphones' }).getByRole('button', { name: '配对并添加' }).click()
  await expect(page.getByText('012345')).toBeVisible()
  await page.getByRole('button', { name: '配对码一致' }).click()
  const device = page.locator('article').filter({ hasText: 'Headphones' })
  await expect(device.getByRole('button', { name: '读取状态' })).toBeVisible()
  await device.getByRole('button', { name: '读取状态' }).click()
  await expect(device).toContainText('电量：42%')
  await expect(device.getByRole('button', { name: '开启', exact: true })).toHaveCount(0)
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  await expect(page.getByText(/未发现尚未添加的设备/)).toBeVisible()
})

test('identifies a Midea air conditioner and reports unsupported BLE pairing', async ({ page }) => {
  const ac = { id: '112233445566', name: '美的蓝牙空调', address: 'test-ac', serial: '12345678AC0001', mac: '112233445566', type: 'midea_ac', rssi: -50 }
  const unknown = { id: 'ble-test', name: 'BLE device', address: 'test-ble', mac: '', type: 'unknown', unsupported: true }
  let saved = false
  await page.route('**/api/**', route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    let data
    if (path === '/api/dashboard/stream') return route.abort()
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/bluetooth/discover') data = [ac, unknown]
    else if (path === '/api/bluetooth/devices' && request.method() === 'GET') data = saved ? [ac] : []
    else if (path === '/api/bluetooth/devices' && request.method() === 'POST') {
      saved = true
      data = { device: ac, verified: true }
    } else if (path.endsWith('/status')) data = { power: false }
    else if (path.endsWith('/power')) data = { power: request.postDataJSON().power }
    else data = {}
    return route.fulfill({ json: { data } })
  })
  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  const unsupported = page.locator('article').filter({ hasText: 'BLE device' })
  await expect(unsupported).toContainText('未知类型')
  await expect(unsupported.getByRole('button', { name: '暂不支持配对' })).toBeDisabled()
  await page.locator('article').filter({ hasText: ac.serial }).getByRole('button', { name: '验证并添加' }).click()
  const device = page.locator('article').filter({ hasText: ac.serial })
  await expect(device).toContainText('美的空调')
  await expect(device).toContainText('状态未知')
  await device.getByRole('button', { name: '读取状态' }).click()
  await expect(device).toContainText('已关闭')
  await device.getByRole('button', { name: '开启', exact: true }).click()
  await expect(device).toContainText('已开启')
})

test('dashboard reads and controls Bluetooth switches without assuming unknown state', async ({ page }) => {
  const device = { id: 'fan-id', name: '客厅风扇', type: 'midea_fan', on: null }
  await page.route('**/api/**', route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    if (path === '/api/dashboard/stream') return route.abort()
    let data = {}
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/dashboard') data = { bluetooth_switches: [device] }
    else if (path.endsWith('/status')) data = { power: false, speed_raw: 1 }
    else if (path.endsWith('/power')) data = { power: request.postDataJSON().power }
    return route.fulfill({ json: { data } })
  })
  await page.goto('/')
  const row = page.locator('.switch-row').filter({ hasText: device.name })
  await expect(row).toContainText('状态未知')
  await row.getByRole('button', { name: '读取状态' }).click()
  await expect(row.getByRole('switch')).toHaveAttribute('aria-checked', 'false')
  await row.getByRole('switch').click()
  await expect(row.getByRole('switch')).toHaveAttribute('aria-checked', 'true')
})
