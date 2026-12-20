import { defineConfig } from 'vite'

const gateway = 'http://127.0.0.1:8080'

export default defineConfig({
  server: {
    host: '127.0.0.1',
    proxy: { '^/admin/': gateway, '^/healthz$': gateway, '^/v1/models$': gateway },
  },
})
