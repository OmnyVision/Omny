import { defineConfig } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

const serverOrigin = process.env.OMNY_SERVER_ORIGIN || 'http://localhost:8080'

export default defineConfig({
  plugins: [react(), tailwindcss()],
  server: {
    proxy: {
      '^/api/v1/logs(?:\\?|$)': process.env.OMNY_LOGS_ORIGIN || serverOrigin,
      '/api': serverOrigin,
      '/ws': {
        target: serverOrigin.replace(/^http/, 'ws'),
        ws: true,
      },
    },
  },
})
