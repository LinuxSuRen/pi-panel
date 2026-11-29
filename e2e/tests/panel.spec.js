import { readFileSync } from 'node:fs'
import { expect, test } from '@playwright/test'

test.describe.configure({ mode: 'serial' })

const initialPassword = () =>
  readFileSync(new URL('../.tmp/initial-admin-password', import.meta.url), 'utf8').trim()

test('bootstrap, alias and GPIO level flow', async ({ page }) => {
  const initial = initialPassword()

  await page.goto('/')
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
  await expect(page.getByText('个引脚已开启')).toBeVisible()

  const card = page.locator('article', { hasText: 'GPIO 17' })
  await card.getByRole('button', { name: /设置.*别名/ }).click()
  await page.getByLabel('别名', { exact: true }).fill('摄像头开关')
  await page.getByRole('button', { name: '保存' }).click()
  await expect(card.getByRole('heading', { name: '摄像头开关' })).toBeVisible()

  const toggle = card.getByRole('switch')
  await expect(toggle).toHaveAttribute('aria-checked', 'false')
  await toggle.click()
  await expect(toggle).toHaveAttribute('aria-checked', 'true')
  await expect(card.getByText('高电平')).toBeVisible()

  await page.reload()
  await expect(page.getByText('个引脚已开启')).toBeVisible()
  const restored = page.locator('article', { hasText: 'GPIO 17' })
  await expect(restored.getByRole('heading', { name: '摄像头开关' })).toBeVisible()
  await expect(restored.getByRole('switch')).toHaveAttribute('aria-checked', 'true')

  await restored.getByRole('switch').click()
  await expect(restored.getByRole('switch')).toHaveAttribute('aria-checked', 'false')

  await page.getByRole('button', { name: '退出' }).click()
  await expect(page.getByRole('button', { name: '登录' })).toBeVisible()
})

test('layout does not overflow at 320px', async ({ page }) => {
  await page.setViewportSize({ width: 320, height: 800 })
  await page.goto('/')
  await page.getByLabel('密码').fill('E2e-Passw0rd!')
  await page.getByRole('button', { name: '登录' }).click()
  await expect(page.getByText('个引脚已开启')).toBeVisible()

  const overflow = await page.evaluate(
    () => document.documentElement.scrollWidth - document.documentElement.clientWidth
  )
  expect(overflow).toBeLessThanOrEqual(0)

  await page.locator('article', { hasText: 'GPIO 17' }).getByRole('button', { name: /设置.*别名/ }).click()
  await expect(page.getByRole('heading', { name: '设置别名' })).toBeVisible()
  const dialog = await page.getByRole('dialog').boundingBox()
  expect(dialog.width).toBeLessThanOrEqual(320)
})
