import { readFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'

test.describe.configure({ mode: 'serial' })

const initialPassword = () =>
  readFileSync(new URL('../.tmp/initial-admin-password', import.meta.url), 'utf8').trim()

async function blockDashboardStream(page) {
  await page.route('**/api/dashboard/stream', route => route.abort())
}

async function loginWith(page, password, { blockStream = true } = {}) {
  if (blockStream) await blockDashboardStream(page)
  await page.getByLabel('密码').fill(password)
  await page.getByRole('button', { name: '登录' }).click()
}

async function expectDashboard(page) {
  // 视图会持久化到 localStorage，重载后可能停留在 GPIO 等其他视图；
  // 先回到首页再断言仪表盘内容。
  await page.getByRole('button', { name: '首页' }).click()
  await expect(page.getByRole('heading', { name: '面板概览' })).toBeVisible()
  await expect(page.getByText('个引脚已开启')).toBeVisible()
}

async function loginAndOpenGPIO(page) {
  await page.goto('/')
  await loginWith(page, 'E2e-Passw0rd!')
  await expectDashboard(page)
  await page.getByRole('button', { name: 'GPIO 管理' }).click()
  await expect(page.getByRole('tab', { name: /已命名/ })).toBeVisible()
}

test('bootstrap, alias and GPIO level flow', async ({ page }) => {
  const initial = initialPassword()

  await page.goto('/')
  await blockDashboardStream(page)
  await expect(page.getByRole('heading', { name: 'pi-panel' })).toBeVisible()

  await page.getByLabel('密码').fill('wrong-password')
  await page.getByRole('button', { name: '登录' }).click()
  await expect(page.getByRole('alert')).toHaveText('用户名或密码不正确')

  await page.getByLabel('密码').fill(initial)
  await page.getByRole('button', { name: '登录' }).click()
  await expect(page.getByRole('heading', { name: '设置新密码' })).toBeVisible()

  await page.getByLabel('当前密码').fill(initial)
  await page.getByLabel('新密码', { exact: true }).fill('E2e-Passw0rd!')
  await page.getByLabel('确认新密码').fill('E2e-Passw0rd!')
  await page.getByRole('button', { name: '保存新密码' }).click()
  await expectDashboard(page)

  await page.getByRole('button', { name: 'GPIO 管理' }).click()
  await expect(page.getByRole('tab', { name: /已命名/ })).toHaveAttribute('aria-selected', 'true')
  await expect(page.getByText('还没有已命名的引脚')).toBeVisible()
  await page.getByRole('tab', { name: /全部引脚/ }).click()

  const card = page.locator('article', { hasText: 'GPIO 17' })
  await card.getByRole('button', { name: /设置.*别名/ }).click()
  await page.getByLabel('别名', { exact: true }).fill('摄像头开关')
  await page.getByRole('button', { name: '保存' }).click()
  await expect(card.getByRole('heading', { name: '摄像头开关' })).toBeVisible()

  const toggle = card.getByRole('switch')
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect(card.getByText('高电平', { exact: true })).toBeVisible()

  await page.reload()
  await expect(page.getByRole('tab', { name: /全部引脚/ })).toBeVisible()
  await expect(page.getByRole('tab', { name: /全部引脚/ })).toHaveAttribute('aria-selected', 'true')
  const restored = page.locator('article', { hasText: 'GPIO 17' })
  await expect(restored.getByRole('heading', { name: '摄像头开关' })).toBeVisible()
  await expect(restored.getByRole('switch')).toHaveAttribute('aria-checked', 'true')

  await restored.getByRole('switch').click()
  await expect(restored.getByRole('switch')).toHaveAttribute('aria-checked', 'false')

  await page.getByRole('button', { name: '退出' }).click()
  await expect(page.getByRole('button', { name: '登录' })).toBeVisible()
})

test('aliased tab and inverted relay semantics', async ({ page }) => {
  await loginAndOpenGPIO(page)

  const aliasedTab = page.getByRole('tab', { name: /已命名/ })
  const allTab = page.getByRole('tab', { name: /全部引脚/ })
  await expect(aliasedTab).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('article')).toHaveCount(1)
  await expect(page.locator('article', { hasText: 'GPIO 17' })).toBeVisible()
  await expect(page.locator('article', { hasText: 'GPIO 18' })).toHaveCount(0)

  await allTab.click()
  await expect(allTab).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('article')).toHaveCount(26)

  await aliasedTab.click()
  await expect(page.locator('article')).toHaveCount(1)
  await allTab.click()

  const card = page.locator('article', { hasText: 'GPIO 17' })
  await card.getByRole('button', { name: /设置.*别名/ }).click()
  await page.getByRole('dialog').getByLabel('电平语义').selectOption({ label: '低电平开启（反相）' })
  await page.getByRole('button', { name: '保存' }).click()
  await expect(page.getByText('已改为低电平开启')).toBeVisible()

  const toggle = card.getByRole('switch')
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect(card.locator('.pin__level')).toContainText('低电平')
  await expect(card.getByText('低电平为开')).toBeVisible()
  await expect(page.locator('.statusbar__summary')).toContainText('1 / 26')

  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await expect(card.locator('.pin__level')).toContainText('高电平')

  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')

  await page.reload()
  await expectDashboard(page)
  await page.getByRole('button', { name: 'GPIO 管理' }).click()
  await expect(allTab).toHaveAttribute('aria-selected', 'true')
  const restored = page.locator('article', { hasText: 'GPIO 17' })
  await expect(restored.getByRole('switch')).toHaveAttribute('aria-checked', 'true')
  await restored.getByRole('button', { name: /设置.*别名/ }).click()
  await expect(page.getByRole('dialog').getByLabel('电平语义')).toHaveValue('true')
  await page.getByRole('button', { name: '取消' }).click()

  await expect(aliasedTab).toContainText('1')
  await aliasedTab.click()
  await expect(page.locator('article')).toHaveCount(1)
  await page.reload()
  await expectDashboard(page)
  await page.getByRole('button', { name: 'GPIO 管理' }).click()
  await expect(aliasedTab).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('article')).toHaveCount(1)
})

test('temporary switch and scheduled task page', async ({ page }) => {
  await loginAndOpenGPIO(page)

  await page.getByRole('tab', { name: /全部引脚/ }).click()
  const card = page.locator('article', { hasText: 'GPIO 18' })
  await card.getByLabel('临时开启时长').selectOption('5')
  await card.getByRole('button', { name: /临时打开.*5 分钟后关闭/ }).click()
  await expect(card.getByRole('switch')).toHaveAttribute('aria-checked', 'true')
  await expect(card.locator('.pin__timer-state')).toContainText('自动关闭')

  await card.getByRole('switch').click()
  await expect(card.getByRole('switch')).toHaveAttribute('aria-checked', 'false')
  await expect(card.locator('.pin__timer-state')).toHaveCount(0)

  await page.getByRole('button', { name: '定时任务' }).click()
  await expect(page.getByRole('heading', { name: '新建定时任务' })).toBeVisible()

  await page.getByLabel('引脚').selectOption('18')
  await page.getByLabel('动作').selectOption('off')
  await page.getByLabel('重复方式').selectOption('daily')
  await page.getByLabel('执行时间').fill('23:59')
  await page.getByRole('button', { name: '创建任务' }).click()

  const row = page.locator('.task-row', { hasText: 'GPIO 18' })
  await expect(row).toContainText('关闭')
  await expect(row).toContainText('每天 23:59')
  await row.getByRole('button', { name: '暂停' }).click()
  await expect(row).toContainText('已暂停')
  await row.getByRole('button', { name: '启用' }).click()
  await row.getByRole('button', { name: '删除' }).click()
  await expect(row).toHaveCount(0)

  await expectDashboard(page)
})

test('board layout identifies pins and roles', async ({ page }) => {
  await loginAndOpenGPIO(page)
  await page.getByRole('button', { name: 'GPIO 布局' }).click()
  await expect(page.locator('.board-page h1')).toBeVisible()
  await expect(page.getByRole('heading', { name: /Pin GPIO 排针/ })).toBeVisible()
  await expect(page.locator('.board-fact', { hasText: '排针' })).toContainText('40 Pin')

  const layout = page.locator('.board-layout')
  await expect(layout.locator('.header-pin--gpio')).toHaveCount(26)
  await expect(layout.locator('.header-pin--power')).toHaveCount(4)
  await expect(layout.locator('.header-pin--ground')).toHaveCount(8)
  await expect(layout.locator('.header-pin--reserved')).toHaveCount(2)
  await expect(layout.locator('.header-pin--power').nth(2)).toContainText('5V')
  await expect(layout.locator('.header-pin--ground').first()).toContainText('GND')
  await expect(layout.locator('.header-pin--reserved').first()).toContainText('ID_SD')

  await layout.getByRole('button', { name: /GPIO18/ }).click()
  await expect(page.getByRole('tab', { name: /全部引脚/ })).toHaveAttribute('aria-selected', 'true')
  await expect(page.locator('article[data-gpio-pin="18"]')).toBeVisible()
})

test('system settings configure thermal protection', async ({ page }) => {
  await page.goto('/')
  await loginWith(page, 'E2e-Passw0rd!')
  await expectDashboard(page)

  await page.getByRole('button', { name: '系统设置' }).click()
  await expect(page.getByRole('heading', { name: 'SoC 高温保护' })).toBeVisible()
  await expect(page.getByRole('switch', { name: '启用高温保护' })).toHaveAttribute('aria-checked', 'true')
  await expect(page.getByLabel('关机温度（°C）')).toHaveValue('85')
  await expect(page.getByLabel('解除温度（°C）')).toHaveValue('75')
  await expect(page.getByLabel('检测间隔（秒）')).toHaveValue('10')

  await page.getByLabel('关机温度（°C）').fill('88')
  await page.getByLabel('解除温度（°C）').fill('76')
  await page.getByRole('button', { name: '保存设置' }).click()
  await expect(page.getByText('高温保护设置已保存')).toBeVisible()

  await page.reload()
  await expectDashboard(page)
  await page.getByRole('button', { name: '系统设置' }).click()
  await expect(page.getByLabel('关机温度（°C）')).toHaveValue('88')
  await expect(page.getByLabel('解除温度（°C）')).toHaveValue('76')

  await page.getByRole('button', { name: '填入默认值' }).click()
  await page.getByRole('button', { name: '保存设置' }).click()
  await expect(page.getByLabel('关机温度（°C）')).toHaveValue('85')
})

test('system settings toggle MCP immediately and retain the choice', async ({ page }) => {
  await page.goto('/')
  await loginWith(page, 'E2e-Passw0rd!')
  await expectDashboard(page)
  await page.getByRole('button', { name: '系统设置' }).click()
  const toggle = page.getByRole('switch', { name: '启用 MCP 服务' })
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  expect((await page.request.post('/mcp', { data: {} })).status()).toBe(404)
  await page.reload()
  await expectDashboard(page)
  await page.getByRole('button', { name: '系统设置' }).click()
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  expect((await page.request.post('/mcp', { data: {} })).status()).toBe(401)
})

test('system settings copy MCP configuration and provide manual fallback', async ({ page }) => {
  await page.addInitScript(() => {
    Object.defineProperty(navigator, 'clipboard', {
      configurable: true,
      value: { writeText: async text => { window.copiedMCPConfig = text } }
    })
  })
  await page.goto('/')
  await loginWith(page, 'E2e-Passw0rd!')
  await expectDashboard(page)
  await page.getByRole('button', { name: '系统设置' }).click()
  await page.getByRole('button', { name: '复制 MCP 配置 JSON' }).click()
  await expect(page.getByText('MCP 配置已复制，请妥善保管令牌')).toBeVisible()
  const config = JSON.parse(await page.evaluate(() => window.copiedMCPConfig))
  const token = readFileSync(new URL('../.tmp/mcp-token', import.meta.url), 'utf8').trim()
  expect(config).toEqual({
    mcpServers: {
      'pi-panel': {
        type: 'http',
        url: 'http://127.0.0.1:18090/mcp',
        headers: { Authorization: `Bearer ${token}` }
      }
    }
  })

  await page.evaluate(() => {
    navigator.clipboard.writeText = async () => { throw new Error('denied') }
    document.execCommand = () => false
  })
  await page.getByRole('button', { name: '复制 MCP 配置 JSON' }).click()
  await expect(page.getByText('无法自动复制，请手动复制已选中的配置')).toBeVisible()
  await expect(page.getByLabel('请手动复制以下配置')).toHaveValue(JSON.stringify(config, null, 2))
})

test('dashboard shows host usage and managed sensors', async ({ page }) => {
  await page.route('**/api/metrics', async route => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          cpu_percent: 17.3,
          memory: { total_bytes: 1024 * 1024 * 1024, used_bytes: 642 * 1024 * 1024, percent: 62.7 },
          disk: { total_bytes: 16 * 1024 * 1024 * 1024, used_bytes: 12 * 1024 * 1024 * 1024, percent: 75 }
        }
      })
    })
  })
  await page.route('**/api/sensors', async route => {
    const response = await route.fetch()
    const payload = await response.json()
    if (route.request().method() === 'GET') {
      payload.data.discovered = [{ address: '28-0316a4b1c2d3', celsius: 23.5 }]
      payload.data.sensors = (payload.data.sensors || []).map(item => ({
        ...item,
        reading: item.enabled
          ? { celsius: 23.5, address: item.address || '28-0316a4b1c2d3', source: '1-wire' }
          : undefined
      }))
    }
    await route.fulfill({ response, json: payload })
  })

  await page.goto('/')
  await loginWith(page, 'E2e-Passw0rd!')
  await expectDashboard(page)
  await expect(page.locator('.metric-card', { hasText: 'CPU 用量' })).toContainText('17.3%')
  await expect(page.locator('.metric-card', { hasText: '内存用量' })).toContainText('62.7%')
  await expect(page.locator('.metric-card', { hasText: '磁盘用量' })).toContainText('75.0%')

  await page.getByRole('button', { name: '传感器', exact: true }).click()
  await expect(page.getByRole('heading', { name: '传感器管理' })).toBeVisible()
  await page.getByRole('button', { name: '添加传感器' }).click()
  await page.getByLabel('名称').fill('环境温度')
  await page.getByLabel('型号').selectOption('ds18b20')
  await page.getByLabel('GPIO 引脚').selectOption('4')
  await page.getByLabel('设备地址（可选）').fill('28-0316a4b1c2d3')
  await page.getByRole('button', { name: '保存' }).click()

  let row = page.locator('.sensor-row', { hasText: '环境温度' })
  await expect(row).toContainText('GPIO 4')
  await expect(row).toContainText('23.5°C')

  await page.getByRole('button', { name: '首页' }).click()
  await expect(page.locator('.sensor-reading', { hasText: '环境温度' })).toContainText('23.5°C')

  await page.getByRole('button', { name: '传感器', exact: true }).click()
  row = page.locator('.sensor-row', { hasText: '环境温度' })
  await row.getByRole('button', { name: '编辑' }).click()
  await page.getByLabel('名称').fill('机箱温度')
  await page.getByRole('button', { name: '保存' }).click()
  await expect(page.locator('.sensor-row', { hasText: '机箱温度' })).toHaveCount(1)

  await page.locator('.sensor-row', { hasText: '机箱温度' }).getByRole('button', { name: '删除' }).click()
  await expect(page.locator('.sensor-row')).toHaveCount(0)
})

test('system temperature and bus status are displayed when available', async ({ page }) => {
  await page.route('**/api/system', async route => {
    const response = await route.fetch()
    const payload = await response.json()
    payload.data.temperature = { celsius: 42.8, source: 'thermal_zone0' }
    payload.data.buses = {
      i2c: { enabled: true, devices: ['i2c-1'] },
      spi: { enabled: false, configured: true, devices: [], config: ['dtparam=spi=on'] },
      uart: {
        enabled: true,
        devices: ['serial0 → ttyAMA0'],
        note: '串口已被内核控制台占用'
      }
    }
    payload.data.audio = {
      cards: ['card 0 [Headphones] bcm2835_headpho - bcm2835 Headphones'],
      output: {
        enabled: true,
        devices: ['00-00 Headphones pcm'],
        note: '板载 3.5mm 模拟输出可用'
      },
      input: {
        enabled: false,
        devices: [],
        note: '树莓派没有内置麦克风，录音需要外接设备'
      }
    }
    await route.fulfill({ response, json: payload })
  })
  let audioOutput = 'alsa_output.default'
  let audioProfile = 'a2dp-sink'
  await page.route('**/api/audio/routing', route => {
    if (route.request().method() === 'PUT') {
      audioOutput = route.request().postDataJSON().device
      return route.fulfill({ status: 204 })
    }
    return route.fulfill({
      json: {
        data: {
          available: true,
          backend: 'PulseAudio 兼容接口',
          outputs: [
            { name: 'alsa_output.default', description: '扬声器' },
            { name: 'bluez_output.freeclip', description: 'HUAWEI FreeClip 2' }
          ],
          inputs: [{ name: 'bluez_input.freeclip', description: 'HUAWEI FreeClip 2 麦克风' }],
          cards: [{
            name: 'bluez_card.freeclip',
            description: 'HUAWEI FreeClip 2',
            active_profile: audioProfile,
            profiles: [
              { name: 'a2dp-sink', description: '高音质播放（A2DP）', available: true },
              { name: 'headset-head-unit', description: '耳机麦克风（HFP/HSP）', available: true }
            ]
          }],
          default_output: audioOutput,
          default_input: 'bluez_input.freeclip'
        }
      }
    })
  })
  await page.route('**/api/audio/profile', route => {
    audioProfile = route.request().postDataJSON().profile
    return route.fulfill({ status: 204 })
  })

  await page.goto('/')
  await loginWith(page, 'E2e-Passw0rd!')
  await expectDashboard(page)

  await expect(page.locator('.chip--temp')).toHaveText('42.8°C')
  await page.getByRole('button', { name: 'GPIO 布局' }).click()
  await expect(page.locator('.board-fact', { hasText: 'SoC 温度' })).toContainText('42.8°C')

  await expect(page.getByRole('heading', { name: '总线状态' })).toBeVisible()
  const busSection = page.locator('section[aria-label="总线状态"]')
  await expect(busSection.locator('.bus-item')).toHaveCount(3)
  await expect(busSection.locator('.bus-item--on')).toHaveCount(2)
  await expect(busSection.locator('.bus-item--pending')).toHaveCount(1)
  await expect(busSection.locator('.bus-item', { hasText: 'I2C' })).toContainText('i2c-1')
  await expect(busSection.locator('.bus-item', { hasText: 'SPI' })).toContainText('待重启')
  await expect(busSection.locator('.bus-item', { hasText: 'UART' })).toContainText('串口已被内核控制台占用')

  const audioSection = page.locator('section[aria-label="音频状态"]')
  await expect(audioSection.getByRole('heading', { name: '音频输入 / 输出' })).toBeVisible()
  await expect(audioSection.locator('.bus-item', { hasText: '音频输出' })).toContainText('可用')
  await expect(audioSection.locator('.bus-item', { hasText: '音频输入' })).toContainText('不可用')
  await expect(audioSection).toContainText('bcm2835 Headphones')
  await expect(audioSection).toContainText('没有内置麦克风')

  const routingSection = page.locator('section[aria-label="音频设备选择"]')
  await expect(routingSection.getByRole('combobox', { name: '音频输出' })).toBeVisible()
  await routingSection.getByRole('combobox', { name: '音频输出' }).selectOption('bluez_output.freeclip')
  await expect(routingSection.getByRole('combobox', { name: '音频输出' })).toHaveValue('bluez_output.freeclip')
  await expect(routingSection.getByRole('combobox', { name: '音频输入' })).toHaveValue('bluez_input.freeclip')
  const bluetoothProfile = routingSection.getByRole('combobox', { name: 'HUAWEI FreeClip 2 音频模式' })
  await bluetoothProfile.selectOption('headset-head-unit')
  await expect(bluetoothProfile).toHaveValue('headset-head-unit')
})

test('dashboard updates from the live stream', async ({ page }) => {
  const event = cpu => `event: snapshot\ndata: ${JSON.stringify({
    data: {
      metrics: {
        cpu_percent: cpu,
        memory: { total_bytes: 1024, used_bytes: 512, percent: 50 },
        disk: { total_bytes: 2048, used_bytes: 1024, percent: 50 }
      },
      at: new Date().toISOString()
    }
  })}\n\n`

  await page.goto('/')
  await page.route('**/api/dashboard/stream', async route => {
    await route.fulfill({
      status: 200,
      contentType: 'text/event-stream',
      headers: { 'Cache-Control': 'no-cache' },
      body: `${event(11.1)}${event(88.8)}retry: 10000\n\n`
    })
  })
  await loginWith(page, 'E2e-Passw0rd!', { blockStream: false })
  await expectDashboard(page)

  await expect(page.locator('.dashboard-live')).toContainText('实时连接')
  const cpuCard = page.locator('.metric-card', { hasText: 'CPU 用量' })
  await expect(cpuCard).toContainText('88.8%')
})

test('dashboard shows named switches even when they are off', async ({ page }) => {
  await loginAndOpenGPIO(page)
  await page.getByRole('tab', { name: /全部引脚/ }).click()
  const card = page.locator('article', { hasText: 'GPIO 22' })
  await card.getByRole('button', { name: /设置.*别名/ }).click()
  await page.getByLabel('别名', { exact: true }).fill('仪表灯')
  await page.getByRole('button', { name: '保存' }).click()
  await expect(card.getByRole('heading', { name: '仪表灯' })).toBeVisible()

  const gpioSwitch = card.getByRole('switch')
  if ((await gpioSwitch.getAttribute('aria-checked')) === 'true') await gpioSwitch.click()
  await expect(gpioSwitch).toHaveAttribute('aria-checked', 'false')

  await page.getByRole('button', { name: '首页' }).click()
  const row = page.locator('.switch-row', { hasText: '仪表灯' })
  await expect(row).toBeVisible()
  await expect(row).toContainText('已关闭')
  await expect(row.getByRole('switch')).toHaveAttribute('aria-checked', 'false')
  await row.getByRole('switch').click()
  await expect(row.getByRole('switch')).toHaveAttribute('aria-checked', 'true')
})

test('layout does not overflow at 320px', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 })
  await page.goto('/')
  await loginWith(page, 'E2e-Passw0rd!')
  await expectDashboard(page)

  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth
  )
  expect(overflow).toBeLessThanOrEqual(0)

  await page.getByRole('button', { name: 'GPIO 管理' }).click()
  await page.locator('article', { hasText: 'GPIO 17' }).getByRole('button', { name: /设置.*别名/ }).click()
  await expect(page.getByRole('heading', { name: '引脚设置' })).toBeVisible()
  const dialog = await page.getByRole('dialog').boundingBox()
  expect(dialog.width).toBeLessThanOrEqual(320)
  await page.getByRole('button', { name: '取消' }).click()

  await page.getByRole('button', { name: '定时任务' }).click()
  await expect(page.getByRole('heading', { name: '新建定时任务' })).toBeVisible()
  const taskOverflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth
  )
  expect(taskOverflow).toBeLessThanOrEqual(0)

  await page.getByRole('button', { name: 'GPIO 布局' }).click()
  await expect(page.getByRole('heading', { name: /Pin GPIO 排针/ })).toBeVisible()
  const boardOverflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth
  )
  expect(boardOverflow).toBeLessThanOrEqual(0)
})
