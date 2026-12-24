import { expect, test } from '@playwright/test'

const meshStatus = {
  platform: 'linux',
  supported: true,
  available: false,
  reason: 'meshd_missing',
  detail: '系统缺少 BlueZ Mesh 守护进程 bluetooth-meshd，安装并启动 bluetooth-mesh 服务后即可控制小米 Mesh 设备。',
  adapters: [{ name: 'hci0' }],
  bluetooth_service_active: true,
  meshd_installed: false,
  service_unit_installed: false,
  service_active: false,
  crypto_available: true,
  crypto_blocked_files: [],
  package_manager: 'apt-get',
  package_name: 'bluez-meshd',
  install_supported: true,
  privileged: false,
  commands: ['sudo apt-get install -y bluez-meshd', 'sudo systemctl enable --now bluetooth-mesh'],
  notes: ['面板当前以非 root 用户运行，不能安装软件包或启动系统服务；请手动执行上面的命令，或让面板以 root 运行。'],
  setup: { state: 'idle' }
}

async function mockPanel(page, { devices = [], powerError = null, hostStatus = meshStatus, refreshed = null } = {}) {
  await page.route('**/api/**', route => {
    const path = new URL(route.request().url()).pathname
    const method = route.request().method()
    if (path === '/api/dashboard/stream') return route.abort()
    let data = {}
    if (path === '/api/me') data = { username: 'admin', must_change_password: false }
    else if (path === '/api/gpios') data = []
    else if (path === '/api/xiaomi/devices') data = devices
    else if (path === '/api/xiaomi/status') data = { devices_count: devices.length, keys_imported: devices.length > 0 }
    else if (path === '/api/bluetooth/mesh/status') data = hostStatus
    else if (path === '/api/xiaomi/devices/refresh' && method === 'POST') {
      data = refreshed || { devices, unanswered: [] }
    }
    else if (path.endsWith('/power') && method === 'PUT') {
      if (powerError) {
        return route.fulfill({ status: 503, json: { error: { code: powerError } } })
      }
      data = { power: true }
    }
    return route.fulfill({ json: { data } })
  })
}

async function openXiaomi(page) {
  await page.goto('/')
  await page.getByRole('button', { name: '小米蓝牙', exact: true }).click()
  await expect(page.getByRole('heading', { name: '小米蓝牙' })).toBeVisible()
}

test('explains a missing Bluetooth Mesh service and offers copyable commands', async ({ page }) => {
  await mockPanel(page)
  await openXiaomi(page)

  await page.getByRole('button', { name: '检查 Mesh 环境' }).click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('蓝牙 Mesh 环境检查')
  await expect(dialog).toContainText('本机硬件支持，蓝牙 Mesh 服务尚未就绪')
  await expect(dialog).toContainText('未安装')
  await expect(dialog).toContainText('hci0')
  await expect(dialog).toContainText('内核 AF_ALG AEAD')
  await expect(dialog).toContainText('sudo apt-get install -y bluez-meshd')
  await expect(dialog).toContainText('非 root')
  // 非 root 时不提供自动安装按钮，只给命令。
  await expect(dialog.getByRole('button', { name: '自动安装并启用' })).toHaveCount(0)
  await dialog.getByRole('button', { name: '关闭' }).click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
})

test('opens the Mesh check dialog when a control request reports mesh_unavailable', async ({ page }) => {
  await mockPanel(page, {
    devices: [{ did: 'plug-1', name: '客厅插座', model: 'mijia.plug', has_unicast: true, unicast: 256, on: false }],
    powerError: 'mesh_unavailable'
  })
  await openXiaomi(page)

  const plug = page.locator('article').filter({ hasText: '客厅插座' })
  await plug.getByRole('switch').click()
  const dialog = page.getByRole('dialog')
  await expect(dialog).toContainText('蓝牙 Mesh 环境检查')
  await expect(dialog).toContainText('bluetooth-meshd')
})

test('keeps the Mesh dialog closed when the host is healthy and only control failed', async ({ page }) => {
  await mockPanel(page, {
    devices: [{ did: 'plug-1', name: '客厅插座', model: 'mijia.plug', has_unicast: true, unicast: 256, on: false }],
    powerError: 'mesh_unavailable',
    hostStatus: {
      ...meshStatus,
      available: true,
      reason: 'ok',
      detail: '蓝牙 Mesh 服务可用。',
      meshd_installed: true,
      service_unit_installed: true,
      service_active: true,
      crypto_available: true,
      commands: []
    }
  })
  await openXiaomi(page)

  const plug = page.locator('article').filter({ hasText: '客厅插座' })
  await plug.getByRole('switch').click()
  await expect(page.getByRole('dialog')).toHaveCount(0)
  await expect(page.getByText('本机 Mesh 服务正常')).toBeVisible()
})

test('reads the real device state from the mesh network on page load', async ({ page }) => {
  const devices = [
    { did: 'plug-1', name: '客厅插座', model: 'mijia.plug', has_unicast: true, unicast: 256, on: null }
  ]
  await mockPanel(page, {
    devices,
    refreshed: {
      devices: [{ ...devices[0], on: true }],
      unanswered: []
    }
  })
  await openXiaomi(page)

  const plug = page.locator('article').filter({ hasText: '客厅插座' })
  await expect(plug).toContainText('已开启')
  await expect(page.getByRole('button', { name: '读取设备状态' })).toBeEnabled()
})

test('marks devices that did not report their state', async ({ page }) => {
  const devices = [
    { did: 'plug-1', name: '客厅插座', model: 'mijia.plug', has_unicast: true, unicast: 256, on: false }
  ]
  await mockPanel(page, {
    devices,
    refreshed: { devices, unanswered: ['plug-1'] }
  })
  await openXiaomi(page)

  const plug = page.locator('article').filter({ hasText: '客厅插座' })
  await expect(plug).toContainText('状态未确认：设备未回报')
})
