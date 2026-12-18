import { defineConfig } from '@playwright/test'

const channel = process.env.PLAYWRIGHT_CHANNEL
const use = {
  baseURL: 'http://127.0.0.1:18090',
  screenshot: 'only-on-failure',
  trace: 'retain-on-failure'
}
if (channel) use.channel = channel

export default defineConfig({
  testDir: './tests',
  timeout: 30000,
  fullyParallel: false,
  workers: 1,
  use,
  webServer: {
    command: 'rm -rf .tmp && ../bin/pi-panel serve --backend mock --mesh-backend mock --listen 127.0.0.1:18090 --data-dir .tmp',
    url: 'http://127.0.0.1:18090/api/health',
    reuseExistingServer: false,
    timeout: 30000
  }
})
