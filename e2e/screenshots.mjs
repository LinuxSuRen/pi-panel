import { mkdirSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { chromium } from '@playwright/test'

const baseURL = process.env.PI_PANEL_BASE_URL || 'http://127.0.0.1:8090'
const password = process.env.PI_PANEL_PASSWORD
if (!password) {
  console.error('请设置 PI_PANEL_PASSWORD（管理员密码）')
  process.exit(1)
}

const outputDir = fileURLToPath(new URL('../docs/screenshots/', import.meta.url))
mkdirSync(outputDir, { recursive: true })

const channel = process.env.PLAYWRIGHT_CHANNEL
const browser = await chromium.launch(channel ? { channel } : {})

async function login(page) {
  await page.route('**/api/dashboard/stream', route => route.abort())
  await page.getByLabel('密码').fill(password)
  await page.getByRole('button', { name: '登录' }).click()
  await page.getByText('个引脚已开启').waitFor()
}

async function mockSensorReadings(page) {
  await page.route('**/api/metrics', async route => {
    await route.fulfill({
      status: 200,
      contentType: 'application/json',
      body: JSON.stringify({
        data: {
          cpu_percent: 14.2,
          memory: { total_bytes: 2 * 1024 * 1024 * 1024, used_bytes: 860 * 1024 * 1024, percent: 42.1 },
          disk: { total_bytes: 16 * 1024 * 1024 * 1024, used_bytes: 9 * 1024 * 1024 * 1024, percent: 56.3 }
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
}

try {
  const desktop = await browser.newContext({ viewport: { width: 1440, height: 900 } })
  const page = await desktop.newPage()

  await page.goto(baseURL)
  await page.getByRole('button', { name: '登录' }).waitFor()
  await page.screenshot({ path: `${outputDir}/login.png` })

  await login(page)
  await mockSensorReadings(page)

  if (process.env.PI_PANEL_SETUP_ALIASES !== '0') {
    await page.evaluate(async () => {
      const request = (path, method, body) =>
        fetch(path, {
          method,
          headers: { 'Content-Type': 'application/json' },
          body: body ? JSON.stringify(body) : undefined
        })
      await request('/api/gpios/18', 'PUT', { alias: '机箱风扇' })
      await request('/api/gpios/17', 'PUT', { alias: '摄像头开关' })
      await request('/api/gpios/17/level', 'PUT', { level: 1 })
      const current = await (await request('/api/sensors', 'GET')).json()
      if (!current.data.sensors.length) {
        await request('/api/sensors', 'POST', {
          name: '环境温度',
          type: 'ds18b20',
          pin: 4,
          address: '28-0316a4b1c2d3',
          enabled: true
        })
      }
    })
    await page.reload()
    await page.getByText('个引脚已开启').waitFor()
  }
  await page.screenshot({ path: `${outputDir}/dashboard.png`, fullPage: true })

  await page.getByRole('button', { name: 'GPIO 管理' }).click()
  await page.locator('article', { hasText: 'GPIO 18' }).getByRole('button', { name: /设置.*别名/ }).click()
  await page.getByRole('heading', { name: '引脚设置' }).waitFor()
  await page.screenshot({ path: `${outputDir}/alias-dialog.png` })
  await page.getByRole('button', { name: '取消' }).click()

  await page.getByRole('button', { name: 'GPIO 布局' }).click()
  await page.locator('.board-page h1').waitFor()
  await page.screenshot({ path: `${outputDir}/board.png`, fullPage: true })
  await page.getByRole('button', { name: '返回面板' }).click()

  await page.getByRole('button', { name: '传感器', exact: true }).click()
  await page.getByRole('heading', { name: '传感器管理' }).waitFor()
  await page.screenshot({ path: `${outputDir}/sensors.png`, fullPage: true })
  await page.getByRole('button', { name: '返回面板' }).click()

  await page.getByRole('button', { name: '定时任务' }).click()
  await page.getByRole('heading', { name: '新建定时任务' }).waitFor()
  await page.screenshot({ path: `${outputDir}/tasks.png`, fullPage: true })
  await page.getByRole('button', { name: '返回面板' }).click()

  await page.getByRole('button', { name: '系统设置' }).click()
  await page.getByRole('heading', { name: 'SoC 高温保护' }).waitFor()
  await page.screenshot({ path: `${outputDir}/settings.png`, fullPage: true })
  await page.getByRole('button', { name: '返回面板' }).click()

  // Mesh 环境检查对话框：mock 后端会给出固定的 Debian 风格诊断。
  await page.getByRole('button', { name: '小米蓝牙', exact: true }).click()
  await page.getByRole('button', { name: '检查 Mesh 环境' }).click()
  await page.getByRole('heading', { name: '蓝牙 Mesh 环境检查' }).waitFor()
  await page.screenshot({ path: `${outputDir}/mesh-setup-dialog.png` })
  await page.getByRole('button', { name: '关闭' }).click()

  const mobile = await browser.newContext({
    viewport: { width: 390, height: 844 },
    deviceScaleFactor: 2,
    isMobile: true,
    hasTouch: true
  })
  const mobilePage = await mobile.newPage()
  await mobilePage.goto(baseURL)
  await login(mobilePage)
  await mobilePage.screenshot({ path: `${outputDir}/mobile.png`, fullPage: true })
} finally {
  await browser.close()
}
