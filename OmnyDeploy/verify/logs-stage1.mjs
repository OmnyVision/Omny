// Exercise the real frontend with the Chromium DevTools protocol (Node 22+).
import {spawn} from 'node:child_process'
import {mkdtemp, readFile, rm} from 'node:fs/promises'
import {tmpdir} from 'node:os'
import {join} from 'node:path'
import {setTimeout as delay} from 'node:timers/promises'
import {once} from 'node:events'

const [origin, host, otherHost, mode] = process.argv.slice(2)
const profile = await mkdtemp(join(tmpdir(), 'omny-logs-browser-'))
const binary = process.env.CHROME_BIN || (process.platform === 'darwin'
  ? '/Applications/Google Chrome.app/Contents/MacOS/Google Chrome' : 'chromium')
const chrome = spawn(binary, ['--headless', '--disable-gpu', '--no-first-run',
  '--remote-debugging-port=0', '--user-data-dir=' + profile, origin + '/login'], {stdio:'ignore'})
const closed = once(chrome, 'close')
let socket
async function wait(description, fn) {
  const end = Date.now() + 15000
  while (Date.now() < end) {
    if (await fn()) return
    await delay(80)
  }
  throw Error('Timed out: ' + description)
}
try {
  let port
  await wait('Chrome startup', async () => {
    try { port = (await readFile(join(profile, 'DevToolsActivePort'), 'utf8')).split('\n')[0]; return port }
    catch (err) { if (err.code !== 'ENOENT') throw err }
  })
  const tabs = await (await fetch('http://127.0.0.1:' + port + '/json')).json()
  socket = new WebSocket(tabs.find(tab => tab.type === 'page').webSocketDebuggerUrl)
  await once(socket, 'open')
  let id = 0
  function evaluate(expression) {
    return new Promise((resolve, reject) => {
      const current = ++id
      const callback = event => {
        const msg = JSON.parse(event.data)
        if (msg.id !== current) return
        socket.removeEventListener('message', callback)
        if (msg.error || msg.result.exceptionDetails) reject(Error('Chrome evaluation failed'))
        else resolve(msg.result.result.value)
      }
      socket.addEventListener('message', callback)
      socket.send(JSON.stringify({id: current, method: 'Runtime.evaluate', params: {expression, returnByValue: true}}))
    })
  }
  const visible = text => wait(text, () => evaluate('document.body.innerText.includes(' + JSON.stringify(text) + ')'))
  const click = text => evaluate("[...document.querySelectorAll('button')].find(b=>b.textContent.includes(" + JSON.stringify(text) + ")).click()")
  const source = value => evaluate(`{const s=document.querySelector('option[value="syslog"]').parentElement;s.value=${JSON.stringify(value)};s.dispatchEvent(new Event('change',{bubbles:true}))}`)
  await wait('login form', () => evaluate("document.querySelectorAll('form input').length===2"))
  await evaluate(`localStorage.setItem('omny-lang','en');
    document.querySelectorAll('form input').forEach((el,i)=>{
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype,'value').set.call(el, ['verify',${JSON.stringify(process.env.STAGE1_PASSWORD)}][i])
      el.dispatchEvent(new Event('input',{bubbles:true}))
    });document.querySelector('form button').click()`)
  await wait('successful login', () => evaluate("location.pathname==='/overview' && !!localStorage.getItem('omny-token')"))
  await evaluate("location.assign('/vms/" + host + "')")
  await wait('host detail', () => evaluate("document.querySelector('h1')?.textContent==='stage1-main'"))
  await click('Logs')
  if (mode === 'outage') {
    await wait('logs section error', () => evaluate("!!document.querySelector('[role=alert]')"))
    await click('Consumption')
    await visible('stage1-metric')
  } else if (mode === 'transfer') {
    await visible('journal after transfer')
    await click('Next')
    await visible("quote ' and newline")
  } else {
    await source('syslog')
    for (const [label, rows, message] of [['1–20 / 42',20,'event-42'],['21–40 / 42',20,'event-22'],['41–42 / 42',2,'event-2']]) {
      await visible(label)
      if (!await evaluate(`document.querySelectorAll('tbody tr').length===${rows} && document.querySelector('tbody tr:last-of-type')!==null && document.querySelector('tbody tr td:last-child').textContent===${JSON.stringify(message)}`)) throw Error('Wrong page ' + label)
      if (rows===20) await click('Next')
    }
    if (!await evaluate("[...document.querySelectorAll('button')].find(b=>b.textContent.includes('Next')).disabled")) throw Error('last page')
    await click('Prev')
    await visible('21–40 / 42')
    await source('auth')
    await visible('auth-only')
    await visible('1–1 / 1')
    // Delay a real HTTP response across an SPA host change, even if React aborts the request.
    await evaluate(`{const original=window.fetch;window.fetch=async (url,options)=>{
      if(!String(url).includes('/logs?')||!String(url).includes('source=syslog'))return original(url,options)
      const res=await original(url,{...options,signal:undefined});await new Promise(r=>window.releaseOldPage=r);return res
    }}`)
    await source('syslog')
    await wait('old response received',()=>evaluate("typeof window.releaseOldPage==='function'"))
    await evaluate(`history.pushState({},'', '/vms/${otherHost}');window.dispatchEvent(new PopStateEvent('popstate'))`)
    await visible('stage1-other')
    await click('Logs')
    await visible('other-host-only')
    await evaluate('window.releaseOldPage()')
    await delay(150)
    if (!await evaluate("document.body.innerText.includes('other-host-only')&&!document.body.innerText.includes('event-42')")) throw Error('stale host data')
  }
  console.log(origin, mode, 'browser OK')
} finally {
  socket?.close()
  chrome.kill()
  await closed
  await rm(profile,{recursive:true,force:true,maxRetries:8,retryDelay:100})
}
