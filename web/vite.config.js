import { defineConfig } from 'vite'
import vue from '@vitejs/plugin-vue'

export default defineConfig({
  plugins: [vue()],
  server: {
    port: 5173,
    proxy: {
      '/api': process.env.VITE_API_PROXY || 'http://127.0.0.1:8080'
    }
  },
  build: {
    outDir: '../internal/server/dist',
    emptyOutDir: true
  }
})
