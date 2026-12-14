import { defineConfig } from 'vitest/config'
import vue from '@vitejs/plugin-vue'

// Component tests run in jsdom against a mocked fetch; the Vite build config
// stays untouched so `npm run build` output is unchanged.
export default defineConfig({
  plugins: [vue()],
  test: {
    environment: 'jsdom',
    include: ['src/**/*.test.js'],
    globals: false,
    restoreMocks: true
  }
})
