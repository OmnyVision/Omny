// Run from the repository root with Node 22 and a built frontend image.
import assert from 'node:assert/strict'
import { execFileSync } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { createServer } from 'node:http'
import { setTimeout as sleep } from 'node:timers/promises'
import { fileURLToPath } from 'node:url'
import { createServer as vite, preview } from 'vite'

const root = fileURLToPath(new URL('../', import.meta.url))
const docker = (...args) => execFileSync('docker', args, { encoding: 'utf8' }).trim()
const network = 'omny-routing-' + process.pid
const address = (id, port) => 'http://' + docker('port', id, port)
const loopback = '127.0.0.1'
const marker = 'routing-fixture'

// The same receiver runs on loopback and in the isolated Docker network.
function receiver(createServer, createHash, marker) {
  const calls = []
  const server = createServer((req, res) => {
    if (req.url === '/count') return res.end(JSON.stringify(calls.splice(0)))
    const call = { path: req.url, method: req.method, auth: req.headers.authorization === 'Bearer ' + marker }
    calls.push(call)
    const status = req.headers['x-test-status']
    if (status === 'hang') {
      res.on('close', () => { call.closed = true })
      return
    }
    res.writeHead(Number(status || 200), { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ result: Array.from({ length: 20 }, (_, logid) => ({ logid })), total: 42 }))
  })
  server.on('upgrade', (req, socket) => {
    const key = createHash('sha1').update(req.headers['sec-websocket-key'] + '258EAFA5-E914-47DA-95CA-C5AB0DC85B11').digest('base64')
    socket.write('HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Accept: ' + key + '\r\n\r\n')
    // One short masked text frame, possibly split across TCP packets.
    let frame = Buffer.alloc(0)
    socket.on('data', chunk => {
      frame = Buffer.concat([frame, chunk])
      if (frame.length < 6 || frame.length < 6 + (frame[1] & 127)) return
      socket.removeAllListeners('data')
      const body = frame.subarray(6).map((b, i) => b ^ frame[2 + i % 4])
      calls.push({ path: req.url, auth: body.toString() === JSON.stringify({ type: 'auth', token: marker }) })
      socket.end(Buffer.from([0x81, 2, 79, 75]))
    })
  })
  return server
}

async function ready(base) {
  const deadline = Date.now() + 30000
  while (Date.now() < deadline) {
    const body = await fetch(base, { redirect: 'manual', signal: AbortSignal.timeout(2000) })
      .then(r => r.ok ? r.text() : null).catch(() => null)
    if (body) return body
    await sleep(250)
  }
  throw Error('HTTP listener did not start')
}

async function check(base, receivers, mode) {
  const counts = () => Promise.all(receivers.map(async url => (await fetch(url + '/count')).json()))
  const valid = mode === 'valid'
  const offline = ['dns', 'closed'].includes(mode)
  const path = '/api/v1/logs'
  const query = '?hostid=1&source=app%2Btest%20x&offset=20&limit=20&from=10&till=90'
  async function probe(url, destination, status = 200, expectedPath = url) {
    const headers = { Authorization: 'Bearer ' + marker, 'X-Test-Status': String(status) }
    const abort = status === 'abort'
    if (abort) headers['X-Test-Status'] = 'hang'
    const signal = AbortSignal.timeout(abort ? 350 : 15000)
    const res = await fetch(base + url, { redirect: 'manual', headers, signal }).catch(err => {
      if (!abort || !signal.aborted) throw err
    })
    const body = await res?.text()
    if (!res?.ok) await sleep(abort ? 1000 : 200)
    const [server, logs] = await counts()
    console.log(mode, url, res?.status ?? 'abort', server.length, logs.length)
    assert.equal(server.length, Number(destination === 'server'))
    assert.equal(logs.length, Number(destination === 'logs'))
    const call = server[0] ?? logs[0]
    if (call) {
      assert.equal(call.method, 'GET')
      assert.equal(call.auth, true)
      assert.equal(call.path, expectedPath)
    }
    if (abort) return assert.ok(!res && call.closed)
    assert.ok(!res.headers.has('location'))
    if (status === 'hang' || offline && !destination) return assert.ok(res.status >= 500)
    if (!destination) {
      assert.equal(res.status, 503)
      assert.match(res.headers.get('content-type'), /^application\/json/)
      assert.equal(res.headers.get('cache-control'), 'no-store')
      return assert.deepEqual(JSON.parse(body), { error: { code: 'logs_unavailable', message: 'Logs service unavailable' } })
    }
    assert.equal(res.status, status)
    if (res.ok) {
      assert.equal(JSON.parse(body).total, 42)
      assert.equal(JSON.parse(body).result.length, 20)
    }
  }

  assert.match(await ready(base + '/'), /id="root"/)
  for (const suffix of ['', '/', query, '/' + query, '/?source=a&source=b']) {
    await probe(path + suffix, valid ? 'logs' : null, 200, path + suffix.replace(/^\//, ''))
  }
  const repeated = '?source=a%2Bb&source=c%20d&offset=20&limit=20'
  for (const [url, expected] of [
    ['/api/v1/%6cogs?hostid=1', path + '?hostid=1'],
    ['/api/v1/log%73/?hostid=1', path + '?hostid=1'],
    ['/api/v%31/l%6fgs/' + repeated, path + repeated],
    ['/%61pi/v1/logs', path],
    ['/api/v1//logs?hostid=1', path + '?hostid=1'],
    ['/api/v1/logs//?hostid=1', path + '?hostid=1'],
    ['/api//v1///%6cogs//' + repeated, path + repeated],
    ['/api/v1//logs?source=a//b&source=x%2Fy', path + '?source=a//b&source=x%2Fy'],
  ]) {
    await probe(url, valid ? 'logs' : null, 200, expected)
  }
  for (const route of ['hosts', 'logs-other', 'logstash', '%6cogs-other', '%256cogs', 'history?itemids=1']) {
    await probe('/api/v1/' + route, 'server')
  }
  assert.deepEqual(await counts(), [[], []])
  const ws = new WebSocket(base.replace(/^http/, 'ws') + '/ws')
  const reply = once(ws, 'message', { signal: AbortSignal.timeout(5000) })
  ws.onopen = () => ws.send(JSON.stringify({ type: 'auth', token: marker }))
  assert.equal((await reply)[0].data, 'OK')
  assert.deepEqual(await counts(), [[{ path: '/ws', auth: true }], []])
  console.log(mode, '/ws', 101, 1, 0)
  if (valid) {
    for (const status of [400, 401, 403, 502, 503, 504, 'abort', 'hang', 200]) {
      await probe(path + query, 'logs', status)
    }
  }
}

async function matrix(env) {
  console.log(env, 'mode path HTTP Server Logs')
  const nginx = env === 'nginx'
  const cleanup = []
  try {
    if (nginx) {
      docker('network', 'create', network)
      cleanup.push(() => docker('network', 'rm', network))
    }
    function start(...args) {
      const id = docker('run', '-d', '--network', network, ...args)
      cleanup.push(() => docker('rm', '-f', id))
      return id
    }
    const receivers = []
    let serverIP
    for (const name of ['is32-server', 'is32-logs']) {
      if (nginx) {
        const code = `(${receiver})(require('http').createServer,require('crypto').createHash,${JSON.stringify(marker)}).listen(8080)`
        const id = start('--network-alias', name, '-p', '127.0.0.1::8080', 'node:22.22.0-alpine', 'node', '-e', code)
        if (name === 'is32-server') {
          serverIP = docker('inspect', '-f', '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}', id)
          assert.match(serverIP, /^\d+\.\d+\.\d+\.\d+$/)
        }
        receivers.push(address(id, '8080'))
      } else {
        const s = receiver(createServer, createHash, marker).listen(0, loopback)
        cleanup.push(() => s.close())
        await once(s, 'listening')
        receivers.push('http://' + loopback + ':' + s.address().port)
      }
      assert.equal(await ready(receivers.at(-1) + '/count'), '[]')
    }
    const [server, logs] = nginx ? ['is32-server:8080', 'is32-logs:8080'] : receivers
    const cases = { unset: undefined, empty: '', whitespace: '  ', same: server.toUpperCase(),
      invalid: nginx ? 'x:80"; return 200;' : logs + '/prefix',
      ...(nginx ? { ipv4: serverIP.replace('.', '.0') + ':8080', upstream: 'OMNY_API:8080', port: 'is32-logs:65536' } :
        { credentials: logs.replace('//', '//user@'), query: logs + '?x', fragment: logs + '#x', scheme: 'ftp://invalid' }),
      closed: nginx ? 'is32-logs:1' : 'http://127.0.0.1:1',
      dns: nginx ? 'missing.invalid:8080' : 'http://missing.invalid:8080',
      valid: nginx ? logs : ' ' + logs + '/ ' }
    for (const [mode, value] of Object.entries(cases)) {
      if (env === 'preview' && !['unset', 'empty', 'same', 'valid'].includes(mode)) continue
      try {
        if (nginx) {
          const id = start('-p', '127.0.0.1::80', '-e', 'OMNY_SERVER_ADDRESS=' + (mode === 'ipv4' ? serverIP + ':8080' : server),
            ...(value === undefined ? [] : ['-e', 'OMNY_LOGS_ADDRESS=' + value]),
            process.env.FRONTEND_IMAGE || 'omny-frontend:is32')
          const base = address(id, '80')
          await ready(base + '/')
          docker('exec', id, 'nginx', '-t')
          console.log(docker('exec', id, 'grep', '-E', 'set [$]logs_backend|proxy_pass http://[$]logs_backend', '/etc/nginx/conf.d/default.conf'))
          await check(base, receivers, mode)
          cleanup.pop()()
        } else {
          process.env.OMNY_SERVER_ORIGIN = server
          if (value === undefined) delete process.env.OMNY_LOGS_ORIGIN
          else process.env.OMNY_LOGS_ORIGIN = value
          const options = { root, logLevel: 'silent', server: { host: loopback, port: 0 },
            preview: { host: loopback, port: 0 }, optimizeDeps: { noDiscovery: true, include: [] } }
          const app = env === 'preview' ? await preview(options) : await vite(options)
          try {
            if (env === 'vite') await app.listen()
            await check('http://' + loopback + ':' + app.httpServer.address().port, receivers, mode)
          } finally { await app.close() }
        }
      } catch (error) {
        throw new Error(env + ' ' + mode, { cause: error })
      }
    }
  } finally {
    for (const close of cleanup.reverse()) {
      try { close() } catch (error) { console.error(error.message); process.exitCode = 1 }
    }
  }
}

// Check both sides of the comparison independently of nginx's DNS resolver.
for (const [server, logs, expected = ''] of [
  ['127.0.0.1:8080', '127.000.000.001:8080'],
  ['127.000.000.001:8080', '127.0.0.1:8080'],
  ['127.0.0.1:8080', '127.0.0.256:8080'],
  ['127.0.0.256:8080', '127.0.0.1:8080'],
  ['127.0.0.1:08080', '127.0.0.1:8080'],
  ['Server.:8080', 'SERVER:08080'],
  ['127.0.0.1:8080', '127.0.0.1:8081', '127.0.0.1:8081'],
  ['omny-server:8080', 'omny-logs:8080', 'omny-logs:8080'],
]) {
  const backend = execFileSync('sh', ['-ec', '. ./15-logs.envsh; echo "$OMNY_LOGS_BACKEND"'], {
    cwd: root, encoding: 'utf8', env: { OMNY_SERVER_ADDRESS: server, OMNY_LOGS_ADDRESS: logs },
  })
  assert.equal(backend.trim(), expected, server + ' vs ' + logs)
}

for (const env of ['vite', 'preview', 'nginx']) await matrix(env)
