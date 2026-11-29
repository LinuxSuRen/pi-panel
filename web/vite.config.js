import { copyFileSync, existsSync, mkdirSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

const here = dirname(fileURLToPath(import.meta.url))
const logoSource = resolve(here, '../docs/logo.svg')

// Keep a single logo source in docs/ and copy it into the built assets. The
// copy in public/ is generated and ignored by git.
function logoSync() {
  return {
    name: 'pi-panel-logo-sync',
    buildStart() {
      if (!existsSync(logoSource)) return
      mkdirSync(resolve(here, 'public'), { recursive: true })
      copyFileSync(logoSource, resolve(here, 'public/logo.svg'))
    }
  }
}

export default defineConfig({
  plugins: [vue(), logoSync()],
  build: {
    outDir: 'dist'
  },
  server: {
    proxy: {
      '/api': 'http://127.0.0.1:8090'
    }
  }
})
