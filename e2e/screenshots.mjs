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
  await page.getByLabel('密码').fill(password)
  await page.getByRole('button', { name: '登录' }).click()
  await page.getByText('个引脚已开启').waitFor()
}

try {
  const desktop = await browser.newContext({ viewport: { width: 1440, height: 900 } })
  const page = await desktop.newPage()

  await page.goto(baseURL)
  await page.getByRole('button', { name: '登录' }).waitFor()
  await page.screenshot({ path: `${outputDir}/login.png` })

  await login(page)

  if (process.env.PI_PANEL_SETUP_ALIASES !== '0') {
    await page.evaluate(async () => {
      const put = (path, body) =>
        fetch(path, {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(body)
        })
      await put('/api/gpios/18', { alias: '机箱风扇' })
      await put('/api/gpios/17', { alias: '摄像头开关' })
      await put('/api/gpios/17/level', { level: 1 })
    })
    await page.reload()
    await page.getByText('个引脚已开启').waitFor()
  }
  await page.screenshot({ path: `${outputDir}/dashboard.png`, fullPage: true })

  await page.locator('article', { hasText: 'GPIO 18' }).getByRole('button', { name: /设置.*别名/ }).click()
  await page.getByRole('heading', { name: '引脚设置' }).waitFor()
  await page.screenshot({ path: `${outputDir}/alias-dialog.png` })
  await page.getByRole('button', { name: '取消' }).click()

  await page.getByRole('button', { name: 'GPIO 布局' }).click()
  await page.locator('.board-page h1').waitFor()
  await page.screenshot({ path: `${outputDir}/board.png`, fullPage: true })
  await page.getByRole('button', { name: '返回面板' }).click()

  await page.getByRole('button', { name: '定时任务' }).click()
  await page.getByRole('heading', { name: '新建定时任务' }).waitFor()
  await page.screenshot({ path: `${outputDir}/tasks.png`, fullPage: true })
  await page.getByRole('button', { name: '返回面板' }).click()

  await page.getByRole('button', { name: '系统设置' }).click()
  await page.getByRole('heading', { name: 'SoC 高温保护' }).waitFor()
  await page.screenshot({ path: `${outputDir}/settings.png`, fullPage: true })
  await page.getByRole('button', { name: '返回面板' }).click()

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
