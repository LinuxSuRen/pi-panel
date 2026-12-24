import { expect, test } from '@playwright/test'

function scanStreamResponse(route, devices, { failure } = {}) {
  const events = [['snapshot', { active: true, scanning: false, devices }]]
  if (failure) events.push(['failure', { code: failure }])
  const body = events.map(([name, data]) => `event: ${name}\ndata: ${JSON.stringify(data)}\n\n`).join('')
  return route.fulfill({
    status: 200,
    headers: { 'Content-Type': 'text/event-stream; charset=utf-8' },
    body
  })
}

test('shows statuses read by the server at startup', async ({ page }) => {
  let requests = 0
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/dashboard/stream') return route.abort()
    let data = {}
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/bluetooth/version') data = { version: '5.3' }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/bluetooth/devices') {
      requests++
      data = [
        { id: 'fan', name: '风扇', status_pending: requests === 1, ...(requests > 1 ? { last_status: { power: true } } : {}) },
        { id: 'headphones', name: '耳机', type: 'headphones', last_status: { name: '耳机', connected: true, battery: 42, firmware_version: '1.4.12' } },
        { id: 'offline', name: '离线设备', type: 'midea_ac', status_error: '读取或控制失败' }
      ]
    }
    return route.fulfill({ json: { data } })
  })
  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await expect(page.getByText('本机适配器协议版本：5.3')).toBeVisible()
  const fan = page.locator('article').filter({ hasText: '风扇' })
  await expect(fan).toContainText('正在读取状态')
  await expect(fan).toContainText('已开启')
  await expect(page.locator('article').filter({ hasText: '耳机' })).toContainText('电量：42%')
  await expect(page.locator('article').filter({ hasText: '耳机' })).toContainText('设备固件版本：1.4.12')
  await expect(page.locator('article').filter({ hasText: '离线设备' })).toContainText('读取或控制失败，状态未知')
  const headphones = page.locator('article').filter({ hasText: '耳机' })
  await headphones.getByRole('button', { name: '耳机', exact: true }).click()
  const details = page.getByRole('dialog')
  await expect(details).toContainText('设备固件版本')
  await expect(details).toContainText('1.4.12')
  await expect(details).toContainText('电量')
  await details.getByRole('button', { name: '关闭' }).click()
})

test('keeps the selected Bluetooth page after refresh and highlights it in navigation', async ({ page }) => {
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/dashboard/stream') return route.abort()
    const responses = {
      '/api/me': { username: 'admin', must_change_password: false },
      '/api/system': {},
      '/api/gpios': [],
      '/api/sensors': { sensors: [] },
      '/api/metrics': {},
      '/api/dashboard': { bluetooth_switches: [] },
      '/api/bluetooth/devices': [],
      '/api/bluetooth/version': { version: '5.3' }
    }
    return route.fulfill({ json: { data: responses[path] || {} } })
  })

  await page.goto('/')
  const bluetoothTab = page.getByRole('button', { name: '蓝牙设备', exact: true })
  await bluetoothTab.click()
  await expect(page.getByRole('heading', { name: '蓝牙设备' })).toBeVisible()
  await expect(bluetoothTab).toHaveText('蓝牙设备')
  await expect(bluetoothTab).toHaveAttribute('aria-current', 'page')

  await page.reload()
  await expect(page.getByRole('heading', { name: '蓝牙设备' })).toBeVisible()
  await expect(page.getByRole('button', { name: '蓝牙设备', exact: true })).toHaveAttribute('aria-current', 'page')
})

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
    else if (path === '/api/bluetooth/scan/start') data = { active: true, scanning: true, devices: saved ? [] : [candidate] }
    else if (path === '/api/bluetooth/scan/heartbeat') return route.fulfill({ status: 204 })
    else if (path === '/api/bluetooth/scan/stream') return scanStreamResponse(route, saved ? [] : [candidate])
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
    if (path === '/api/bluetooth/scan/start') {
      return route.fulfill({ status: 503, json: { error: { code: 'bluetooth_unavailable' } } })
    }
    if (path === '/api/bluetooth/scan/stream') return scanStreamResponse(route, [])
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
    mac: '010203040506', serial: '', type: 'headphones', firmware_version: '1.4.12'
  }
  const status = { name: 'Headphones', connected: true, battery: 42, firmware_version: '1.4.12' }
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
    else if (path === '/api/bluetooth/scan/start') data = { active: true, scanning: true, devices: saved ? [] : [candidate] }
    else if (path === '/api/bluetooth/scan/heartbeat') return route.fulfill({ status: 204 })
    else if (path === '/api/bluetooth/scan/stream') return scanStreamResponse(route, saved ? [] : [candidate])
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
    } else if (path.endsWith('/connection')) {
      status.connected = request.postDataJSON().connected
      data = { connected: status.connected }
    } else if (path.endsWith('/status')) data = status
    else data = {}
    return route.fulfill({ json: { data } })
  })
  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  const candidateRow = page.locator('article').filter({ hasText: 'Headphones' })
  await expect(candidateRow).toContainText('设备固件版本：1.4.12')
  await candidateRow.getByRole('button', { name: 'Headphones', exact: true }).click()
  const details = page.getByRole('dialog')
  await expect(details).toContainText('设备 ID')
  await expect(details).toContainText('classic-010203040506')
  await expect(details).toContainText('1.4.12')
  await details.getByRole('button', { name: '关闭' }).click()
  await candidateRow.getByRole('button', { name: '配对并添加' }).click()
  await expect(page.getByText('012345')).toBeVisible()
  await expect(page.getByRole('dialog')).toBeVisible()
  await page.getByRole('button', { name: '配对码一致' }).click()
  const pairingDialog = page.getByRole('dialog')
  await expect(pairingDialog).toContainText('配对完成')
  await pairingDialog.getByRole('button', { name: '关闭' }).click()
  const device = page.locator('article').filter({ hasText: 'Headphones' })
  await expect(device.getByRole('button', { name: '读取状态' })).toBeVisible()
  await device.getByRole('button', { name: '读取状态' }).click()
  await expect(device).toContainText('电量：42%')
  await expect(device).toContainText('设备固件版本：1.4.12')
  await expect(device.getByRole('button', { name: '开启', exact: true })).toHaveCount(0)
  await device.getByRole('button', { name: '断开' }).click()
  await expect(device.getByRole('button', { name: '连接' })).toBeVisible()
  await device.getByRole('button', { name: '连接' }).click()
  await expect(device.getByRole('button', { name: '断开' })).toBeVisible()
  await page.getByRole('button', { name: '停止扫描' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  await expect(page.getByText('未发现尚未添加的设备，请确认设备可发现且距离足够近后重试。')).toBeVisible()
})

test('shows a BlueZ authentication cancellation in the pairing dialog', async ({ page }) => {
  const candidate = {
    id: 'classic-010203040506', name: 'HUAWEI FreeClip 2', address: '010203040506',
    mac: '010203040506', serial: '', type: 'headphones'
  }
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/dashboard/stream') return route.abort()
    if (path === '/api/bluetooth/scan/stream') return scanStreamResponse(route, [candidate])
    let data
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios' || path === '/api/bluetooth/devices') data = []
    else if (path === '/api/bluetooth/scan/start') data = { active: true, scanning: true, devices: [candidate] }
    else if (path === '/api/bluetooth/pairings' && route.request().method() === 'POST') {
      data = { id: 'failed-pairing', state: 'pairing', device: candidate, prompt: null }
    } else if (path === '/api/bluetooth/pairings/failed-pairing') {
      data = {
        id: 'failed-pairing',
        state: 'failed',
        error: '蓝牙配对失败: Authentication Canceled',
        device: candidate
      }
    } else data = {}
    return route.fulfill({ json: { data } })
  })

  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  const candidateRow = page.locator('article').filter({ hasText: 'HUAWEI FreeClip 2' })
  await candidateRow.getByRole('button', { name: '配对并添加' }).click()
  const pairingDialog = page.getByRole('dialog')
  await expect(pairingDialog).toBeVisible()
  await expect(pairingDialog).toContainText('设备取消了配对')
  await expect(pairingDialog).toContainText('暂时断开它与其他设备的连接')
})

test('identifies a Midea air conditioner and reports unsupported BLE pairing', async ({ page }) => {
  const ac = { id: '112233445566', name: '美的蓝牙空调', address: 'test-ac', serial: '12345678AC0001', mac: '112233445566', type: 'midea_ac', rssi: -50 }
  const unknown = { id: 'ble-test', name: 'BLE device', address: 'test-ble', mac: '', type: 'unknown', unsupported: true }
  let saved = false
  let scans = 0
  await page.route('**/api/**', route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    let data
    if (path === '/api/dashboard/stream') return route.abort()
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/bluetooth/scan/start') {
      scans++
      data = { active: true, scanning: true, devices: [ac, unknown] }
    }
    else if (path === '/api/bluetooth/scan/heartbeat') return route.fulfill({ status: 204 })
    else if (path === '/api/bluetooth/scan/stream') return scanStreamResponse(route, [ac, unknown])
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
  const filter = page.getByRole('checkbox', { name: '显示不支持的设备' })
  await expect(filter).toBeChecked()
  await filter.uncheck()
  await expect(unsupported).toHaveCount(0)
  await expect(page.locator('article').filter({ hasText: ac.serial })).toBeVisible()
  await filter.check()
  await expect(unsupported).toBeVisible()
  expect(scans).toBe(1)
  await page.locator('article').filter({ hasText: ac.serial }).getByRole('button', { name: '验证并添加' }).click()
  await filter.uncheck()
  await expect(page.getByText('没有可显示的设备，可选择显示不支持的设备。')).toBeVisible()
  await filter.check()
  await expect(unsupported).toBeVisible()
  const device = page.locator('article').filter({ hasText: ac.serial })
  await expect(device).toContainText('美的空调')
  await expect(device).toContainText('状态未知')
  await device.getByRole('button', { name: '读取状态' }).click()
  await expect(device).toContainText('已关闭')
  await device.getByRole('button', { name: '开启', exact: true }).click()
  await expect(device).toContainText('已开启')
})

test('shows Bluetooth topology, refreshes automatically and stops when closed', async ({ page }) => {
  const candidates = [
    { id: 'headphones', name: 'Headphones', type: 'headphones', rssi: -42 },
    { id: 'speaker', name: 'Portable Speaker', type: 'audio', rssi: -45 },
    { id: 'keyboard', name: 'Keyboard', type: 'peripheral', rssi: -81 },
    { id: 'unknown', name: 'Unknown Signal', type: 'unknown', rssi: 0 },
    {
      id: 'ewd-beacon', name: 'EWD104-BT58', type: 'unknown', rssi: -62,
      device_profile: {
        vendor: '成都亿佰特电子科技有限公司',
        product: 'EWD104-BT58 系列低功耗 iBeacon 蓝牙信标',
        category: '蓝牙信标 / 资产定位标签',
        protocol: 'BLE 5.3',
        confidence: 'name_match',
        summary: '广播名称与官方型号匹配，但无法仅凭名称验证设备真伪。',
        sources: [{ label: '亿佰特官方产品页', url: 'https://www.ebyte.com/product/2977.html' }]
      }
    },
    {
      id: 'mobike-lock', name: 'mobike', type: 'unknown', rssi: -72,
      device_profile: {
        vendor: 'Mobike Technology',
        product: '共享单车智能锁（推测）',
        category: '共享单车 / 智能车锁',
        protocol: 'Bluetooth Low Energy',
        confidence: 'inferred',
        summary: '公开资料显示 Mobike 智能锁使用 BLE 与手机通信；仅凭广播名称无法确认具体设备或型号。',
        sources: [{ label: 'Nordic Semiconductor 公告', url: 'https://www.nordicsemi.com/Nordic-news/2017/06/Mobike-smart-lock' }]
      }
    },
    { id: 'unnamed-device', name: '未命名蓝牙设备', rssi: -50 },
    { id: 'empty-name-device', name: '   ', rssi: -50 }
  ]
  let scans = 0
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    if (path === '/api/dashboard/stream') return route.abort()
    let data = {}
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/bluetooth/devices') data = []
    else if (path === '/api/bluetooth/discover') {
      scans++
      data = candidates
    }
    return route.fulfill({ json: { data } })
  })

  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '查看蓝牙拓扑' }).click()

  const topology = page.locator('.bluetooth-topology')
  await expect(topology).toBeVisible()
  await expect(topology.locator('.bluetooth-topology__ring-label')).toHaveCount(5)
  await expect(topology.locator('.bluetooth-topology__ring-label').filter({ hasText: '约 -40 dBm' })).toBeVisible()
  await expect(topology.locator('.bluetooth-topology__ring-label').filter({ hasText: '约 -80 dBm' })).toBeVisible()
  await expect(topology.getByRole('button', { name: '查看 unnamed-device 的详情' })).toHaveCount(0)
  const showUnnamed = page.getByRole('checkbox', { name: '显示未命名设备' })
  await expect(showUnnamed).not.toBeChecked()
  await expect(topology.getByRole('button', { name: '查看 empty-name-device 的详情' })).toHaveCount(0)
  await showUnnamed.check()
  await expect(topology.getByRole('button', { name: '查看 unnamed-device 的详情' })).toBeVisible()
  await expect(topology.getByRole('button', { name: '查看 empty-name-device 的详情' })).toBeVisible()
  await expect(topology.locator('.bluetooth-topology__ring-label')).toHaveCount(6)

  await topology.getByRole('button', { name: '查看 Headphones 的详情' }).click()
  const details = page.getByRole('dialog')
  await expect(details).toContainText('Headphones')
  await expect(details).toContainText('-42 dBm')
  await details.getByRole('button', { name: '关闭' }).click()

  await topology.getByRole('button', { name: '查看 Unknown Signal 的详情' }).click()
  await expect(details).toContainText('系统未提供')
  await expect(details).not.toContainText('0 dBm')
  await details.getByRole('button', { name: '关闭' }).click()

  await topology.getByRole('button', { name: '查看 EWD104-BT58 的详情' }).click()
  await expect(details).toContainText('BLE 5.3')
  await expect(details).toContainText('名称匹配（未验证设备真伪）')
  await expect(details.getByRole('link', { name: '亿佰特官方产品页' })).toHaveAttribute('href', 'https://www.ebyte.com/product/2977.html')
  await details.getByRole('button', { name: '关闭' }).click()

  await topology.getByRole('button', { name: '查看 mobike 的详情' }).click()
  await expect(details).toContainText('共享单车智能锁（推测）')
  await expect(details).toContainText('推测，建议核实')
  await details.getByRole('button', { name: '关闭' }).click()

  await expect.poll(() => scans, { timeout: 8000 }).toBeGreaterThan(1)
  await page.getByRole('button', { name: '关闭拓扑' }).click()
  const stoppedAt = scans
  await page.waitForTimeout(3300)
  expect(scans).toBe(stoppedAt)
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

test('adds a discovered device to the current tools from the topology detail dialog', async ({ page }) => {
  const candidate = {
    id: '112233445566', name: '美的蓝牙风扇', serial: '12345678FA0001',
    address: 'test-address', mac: '112233445566', rssi: -52
  }
  let saved = false
  let addedName = ''
  await page.route('**/api/**', route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const method = request.method()
    let data
    if (path === '/api/dashboard/stream') return route.abort()
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/bluetooth/devices' && method === 'GET') data = saved ? [{ ...candidate, name: '客厅风扇' }] : []
    else if (path === '/api/bluetooth/devices' && method === 'POST') {
      saved = true
      addedName = request.postDataJSON().name
      data = { device: candidate, power: false }
    } else if (path === '/api/bluetooth/discover') data = saved ? [] : [candidate]
    else data = {}
    return route.fulfill({ json: { data } })
  })

  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '查看蓝牙拓扑' }).click()
  const topology = page.locator('.bluetooth-topology')
  await expect(topology).toBeVisible()
  await topology.getByRole('button', { name: '查看 美的蓝牙风扇 的详情' }).click()
  const details = page.getByRole('dialog')
  await expect(details).toContainText('美的蓝牙风扇')
  await expect(details.getByRole('button', { name: '验证并添加到当前工具' })).toBeVisible()
  await details.getByLabel('设备名称').fill('客厅风扇')
  await details.getByRole('button', { name: '验证并添加到当前工具' }).click()
  await expect(details).not.toBeVisible()
  expect(addedName).toBe('客厅风扇')
  const device = page.locator('article').filter({ hasText: '客厅风扇' })
  await expect(device).toBeVisible()
  await expect(device).toContainText('已关闭')
})

test('discovers a Xiaomi battery, adds it and reports presence without power control', async ({ page }) => {
  const candidate = {
    id: 'xiaomi-C43A351CA2FC', name: '小米电池', serial: '001C', address: 'test-address',
    mac: 'C43A351CA2FC', type: 'xiaomi_battery', transport: 'ble', rssi: -65,
    device_profile: {
      vendor: 'Xiaomi Inc.', product: '小米电池（电池供电信标）', category: '电池设备 / 在场信标',
      protocol: 'Xiaomi Present 广播（厂商 ID 0x038F）', confidence: 'vendor_beacon',
      summary: '按小米厂商广播识别的电池供电信标设备；仅广播在场状态，不提供可连接服务，因此无法远程开关机。',
      sources: [{ label: 'Bluetooth SIG 分配的厂商 ID 列表（Xiaomi Inc. 0x038F）', url: 'https://www.bluetooth.com/specifications/assigned-numbers/' }]
    }
  }
  const device = { ...candidate }
  delete device.rssi
  delete device.device_profile
  let saved = false
  await page.route('**/api/**', route => {
    const request = route.request()
    const path = new URL(request.url()).pathname
    const method = request.method()
    let data
    if (path === '/api/dashboard/stream') return route.abort()
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/bluetooth/devices' && method === 'GET') data = saved ? [device] : []
    else if (path === '/api/bluetooth/devices' && method === 'POST') {
      saved = true
      data = { device, present: true }
    } else if (path === '/api/bluetooth/scan/start') data = { active: true, scanning: true, devices: [candidate] }
    else if (path === '/api/bluetooth/scan/heartbeat') return route.fulfill({ status: 204 })
    else if (path === '/api/bluetooth/scan/stream') return scanStreamResponse(route, saved ? [] : [candidate])
    else if (path === '/api/bluetooth/discover') data = [{ ...candidate, rssi: -65 }]
    else if (path.endsWith('/status')) data = { present: true }
    else data = {}
    return route.fulfill({ json: { data } })
  })

  await page.goto('/')
  await page.getByRole('button', { name: '蓝牙设备' }).click()
  await page.getByRole('button', { name: '扫描蓝牙设备' }).click()
  const result = page.locator('article').filter({ hasText: '小米电池' })
  await expect(result).toContainText('小米电池（电池供电信标）')
  await expect(result).toContainText('厂商广播识别（未验证设备真伪）')
  await result.getByRole('button', { name: '添加', exact: true }).click()
  const added = page.locator('article').filter({ hasText: '小米电池' })
  await expect(added).toContainText('电池设备仅广播在场状态，不支持远程开关机')
  await expect(added).toContainText('在场广播中')
  await expect(added.getByRole('button', { name: '开启', exact: true })).toHaveCount(0)
  await expect(added.getByRole('button', { name: '关闭', exact: true })).toHaveCount(0)
  await added.getByRole('button', { name: '读取状态' }).click()
  await expect(added).toContainText('在场广播中')
  await page.getByRole('button', { name: '停止扫描' }).click()

  await page.getByRole('button', { name: '查看蓝牙拓扑' }).click()
  const topology = page.locator('.bluetooth-topology')
  await expect(topology).toBeVisible()
  await topology.getByRole('button', { name: '查看 小米电池 的详情' }).click()
  const details = page.getByRole('dialog')
  await expect(details).toContainText('在场状态')
  await expect(details).toContainText('在场广播中')
  await expect(details).toContainText('产品 ID')
  await expect(details).toContainText('001C')
  await expect(details).toContainText('小米电池（电池供电信标）')
  await details.getByRole('button', { name: '关闭' }).click()
})
