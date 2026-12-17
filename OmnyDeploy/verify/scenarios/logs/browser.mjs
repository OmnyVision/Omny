// Exercise the real frontend with the Chromium DevTools protocol (Node 22+).
import { spawn } from 'node:child_process'
import { mkdtemp, readFile, rm } from 'node:fs/promises'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { once } from 'node:events'

const [origin, host, otherHost, mode] = process.argv.slice(2)
const binary =
  process.env.CHROME_BIN ||
  (process.platform === 'darwin'
    ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome'
    : 'chromium')

async function wait(description, fn) {
  const end = Date.now() + 15000
  while (Date.now() < end) {
    if (await fn()) return
    await delay(80)
  }
  throw Error('Timed out: ' + description)
}
class ChromeSession {
  id = 0

  async open(origin) {
    this.profile = await mkdtemp(join(tmpdir(), 'omny-logs-browser-'))
    this.chrome = spawn(
      binary,
      [
        '--headless',
        '--disable-gpu',
        '--no-first-run',
        '--remote-debugging-port=0',
        '--user-data-dir=' + this.profile,
        origin + '/login',
      ],
      { stdio: 'ignore' },
    )
    this.closed = new Promise((resolve) => this.chrome.once('close', resolve))
    await once(this.chrome, 'spawn')
    let port
    await wait('Chrome startup', async () => {
      try {
        port = (await readFile(join(this.profile, 'DevToolsActivePort'), 'utf8')).split('\n')[0]
        return port
      } catch (err) {
        if (err.code !== 'ENOENT') throw err
      }
    })
    const tabs = await (await fetch('http://127.0.0.1:' + port + '/json')).json()
    this.socket = new WebSocket(tabs.find((tab) => tab.type === 'page').webSocketDebuggerUrl)
    await once(this.socket, 'open')
  }

  // The function runs in the tab. Only JSON arguments cross the DevTools boundary.
  evaluate(fn, ...args) {
    const expression = '(' + fn.toString() + ')(...' + JSON.stringify(args) + ')'
    const socket = this.socket
    const id = ++this.id
    return new Promise((resolve, reject) => {
      const cleanup = () => {
        clearTimeout(timer)
        socket.removeEventListener('message', onMessage)
        socket.removeEventListener('close', onClose)
      }
      const fail = (reason) => {
        cleanup()
        reject(new Error(reason))
      }
      const onClose = () => fail('Chrome disconnected')
      const onMessage = (event) => {
        const msg = JSON.parse(event.data)
        if (msg.id !== id) return
        cleanup()
        if (msg.error || msg.result.exceptionDetails) reject(new Error('Chrome evaluation failed'))
        else resolve(msg.result.result.value)
      }
      const timer = setTimeout(() => fail('Chrome evaluation timed out'), 15000)
      socket.addEventListener('message', onMessage)
      socket.addEventListener('close', onClose)
      socket.send(
        JSON.stringify({
          id,
          method: 'Runtime.evaluate',
          params: { expression, returnByValue: true },
        }),
      )
    })
  }

  async close() {
    this.socket?.close()
    this.chrome?.kill()
    await this.closed
    if (this.profile)
      await rm(this.profile, { recursive: true, force: true, maxRetries: 8, retryDelay: 100 })
  }
}

class LogsPage {
  constructor(browser) {
    this.evaluate = browser.evaluate.bind(browser)
  }
  visible(text) {
    return wait(text, () => this.evaluate((label) => document.body.innerText.includes(label), text))
  }

  click(text) {
    return this.evaluate((label) => {
      const buttons = [...document.querySelectorAll('button')]
      buttons.find((button) => button.textContent.includes(label)).click()
    }, text)
  }

  source(value) {
    return this.evaluate((source) => {
      const select = document.querySelector('option[value="syslog"]').parentElement
      select.value = source
      select.dispatchEvent(new Event('change', { bubbles: true }))
    }, value)
  }

  async open(host, password) {
    await wait('login form', () =>
      this.evaluate(() => document.querySelectorAll('form input').length === 2),
    )
    await this.evaluate(
      (credentials) => {
        localStorage.setItem('omny-lang', 'en')
        const setValue = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value').set
        document.querySelectorAll('form input').forEach((input, index) => {
          setValue.call(input, credentials[index])
          input.dispatchEvent(new Event('input', { bubbles: true }))
        })
        document.querySelector('form button').click()
      },
      ['verify', password],
    )
    await wait('successful login', () =>
      this.evaluate(
        () => location.pathname === '/overview' && !!localStorage.getItem('omny-token'),
      ),
    )
    await this.evaluate((id) => location.assign('/vms/' + id), host)
    await wait('host detail', () =>
      this.evaluate(() => document.querySelector('h1')?.textContent === 'stage1-main'),
    )
    await this.click('Logs')
  }

  async verifyOutage() {
    await wait('logs section error', () =>
      this.evaluate(() => !!document.querySelector('[role=alert]')),
    )
    await this.click('Consumption')
    await this.visible('stage1-metric')
  }

  async verifyTransfer() {
    await this.visible('journal after transfer')
    await this.click('Next')
    await this.visible("quote ' and newline")
  }

  async verifyPagination() {
    await this.source('syslog')
    for (const [label, rows, message] of [
      ['1–20 / 42', 20, 'event-42'],
      ['21–40 / 42', 20, 'event-22'],
      ['41–42 / 42', 2, 'event-2'],
    ]) {
      await this.visible(label)
      const page = await this.evaluate(() => ({
        rows: document.querySelectorAll('tbody tr').length,
        first: document.querySelector('tbody tr td:last-child')?.textContent,
        nextDisabled: [...document.querySelectorAll('button')].find((button) =>
          button.textContent.includes('Next'),
        ).disabled,
      }))
      if (page.rows !== rows || page.first !== message) throw Error('Wrong page ' + label)
      if (rows === 20) await this.click('Next')
      else if (!page.nextDisabled) throw Error('Next enabled on last page')
    }
    await this.click('Prev')
    await this.visible('21–40 / 42')
    await this.source('auth')
    await this.visible('auth-only')
    await this.visible('1–1 / 1')
  }

  async verifyHostChange(otherHost) {
    // Delay a real HTTP response across an SPA host change, even if React aborts the request.
    await this.evaluate(() => {
      const original = window.fetch
      window.fetch = async (url, options) => {
        const delayed = String(url).includes('/logs?') && String(url).includes('source=syslog')
        if (!delayed) return original(url, options)
        const response = await original(url, { ...options, signal: undefined })
        await new Promise((resolve) => {
          window.releaseOldPage = resolve
        })
        return response
      }
    })
    await this.source('syslog')
    await wait('old response received', () =>
      this.evaluate(() => typeof window.releaseOldPage === 'function'),
    )
    await this.evaluate((id) => {
      history.pushState({}, '', '/vms/' + id)
      window.dispatchEvent(new PopStateEvent('popstate'))
    }, otherHost)
    await this.visible('stage1-other')
    await this.click('Logs')
    await this.visible('other-host-only')
    await this.evaluate(() => window.releaseOldPage())
    await delay(150)
    const text = await this.evaluate(() => document.body.innerText)
    if (!text.includes('other-host-only') || text.includes('event-42'))
      throw Error('stale host data')
  }
}

const browser = new ChromeSession()
try {
  await browser.open(origin)
  const page = new LogsPage(browser)
  await page.open(host, process.env.STAGE1_PASSWORD)
  if (mode === 'outage') await page.verifyOutage()
  else if (mode === 'transfer') await page.verifyTransfer()
  else {
    await page.verifyPagination()
    await page.verifyHostChange(otherHost)
  }
  console.log(origin, mode, 'browser OK')
} finally {
  await browser.close()
}
