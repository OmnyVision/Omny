import { defineConfig, type PreviewServer, type ProxyOptions, type ViteDevServer } from 'vite'
import react from '@vitejs/plugin-react'
import tailwindcss from '@tailwindcss/vite'

const logsPath = '/api/v1/logs'

function origin(value = '') {
  const raw = value.trim()
  if (/:\/?$/.test(raw) || !/^https?:\/\/[^/?#@\\\s]+\/?$/i.test(raw)) return
  try {
    const url = new URL(raw)
    if (url.port === '0') return
    if (!url.hostname.startsWith('[') && !url.hostname.replace(/\.$/, '').split('.').every(
      label => /^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?$/.test(label),
    )) return
    return url
  } catch {
    return
  }
}

const server = origin(process.env.OMNY_SERVER_ORIGIN) ?? new URL('http://localhost:8080')
const logs = origin(process.env.OMNY_LOGS_ORIGIN)
const endpoint = (url: URL) =>
  url.hostname.replace(/\.$/, '') + ':' + (url.port || (url.protocol === 'https:' ? '443' : '80'))
const target = logs && endpoint(logs) !== endpoint(server) ? logs.origin : undefined

function guardLogs({ middlewares }: ViteDevServer | PreviewServer) {
  middlewares.use((req, res, next) => {
    const url = req.url ?? ''
    const end = url.indexOf('?')
    // Match the proxy's slash normalization without changing the query or decoding separators.
    const path = url.slice(0, end < 0 ? url.length : end).replace(/%([a-f0-9]{2})/gi, (escape, hex: string) => {
      const char = String.fromCharCode(parseInt(hex, 16))
      return /[a-z0-9]/i.test(char) ? char : escape
    }).replace(/\/{2,}/g, '/')
    if (path !== logsPath && path !== logsPath + '/') return next()
    if (target) {
      req.url = logsPath + (end < 0 ? '' : url.slice(end))
      return next()
    }

    res.writeHead(503, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' })
    res.end('{"error":{"code":"logs_unavailable","message":"Logs service unavailable"}}')
  })
}

export default defineConfig({
  plugins: [react(), tailwindcss(), {
    name: 'omny-logs',
    configureServer: guardLogs,
    configurePreviewServer: guardLogs,
  }],
  server: {
    proxy: {
      ...(target && {
        [`^${logsPath}(?:\\?|$)`]: {
          target,
          configure(proxy) {
            proxy.on('proxyReq', (outgoing, _req, res) => {
              const timer = setTimeout(() => outgoing.destroy(), 10000)
              outgoing.once('close', () => clearTimeout(timer))
              res.once('close', () => outgoing.destroy())
            })
          },
        } satisfies ProxyOptions,
      }),
      '/api': server.origin,
      '/ws': { target: server.origin.replace(/^http/, 'ws'), ws: true },
    },
  },
})
