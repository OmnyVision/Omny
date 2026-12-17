// Run in the loaded login page of a disposable browser profile.
// Deliberately settle promises even after abort to exercise stale continuations.
async function verifyHostDetail() {
  const sleep = ms => new Promise(resolve => setTimeout(resolve, ms))
  const check = (condition, message) => { if (!condition) throw Error(message) }
  async function until(test, message) {
    for (let i = 0; i < 150; i++) {
      const value = test()
      if (value) return value
      await sleep(20)
    }
    throw Error(message)
  }
  const requests = []
  const fetch = window.fetch.bind(window)
  const originalInterval = window.setInterval
  let tick
  window.setInterval = (cb, delay, ...args) => {
    if (delay === 30000) tick = cb
    return originalInterval(cb, delay, ...args)
  }
  window.fetch = (url, init) => {
    if (!String(url).startsWith('/api/v1/')) return fetch(url, init)
    return new Promise((resolve, reject) => requests.push({
      url: String(url).slice('/api/v1'.length), signal: init?.signal,
      ok: (result, total = 0) => resolve(new Response(JSON.stringify({ result, total }))),
      status: status => resolve(new Response(JSON.stringify({ error: { code: 'internal' } }), { status })),
      fail: () => reject(new Error('controlled failure')),
    }))
  }
  localStorage.setItem('omny-token', 'host-detail-ui-test')
  function navigate(path) {
    history.pushState({}, '', path)
    dispatchEvent(new PopStateEvent('popstate'))
  }
  const request = (prefix, index = 0) => until(
    () => requests.filter(r => r.url.startsWith(prefix))[index], 'missing request ' + prefix + ' #' + index)
  const text = () => document.body.innerText
  const shows = label => until(() => text().includes(label), 'missing ' + label)
  const button = label => Array.from(document.querySelectorAll('button')).find(b => b.innerText.includes(label))
  const item = id => ({ itemid: id, key: 'count', name: 'metric-' + id, value_type: 3 })
  const point = (id, v) => [{ itemid: id, clock: 1700000000, value: String(v) }]
  const log = message => [{ logid: 1, hostid: 102, clock: 1700000000, message, source: 'auth', severity: 'INFO' }]
  try {
    navigate('/vms/101')
    const oldHeader = await request('/hosts/101')
    const oldItems = await request('/items?hostid=101')
    navigate('/vms/102')
    const header = await request('/hosts/102')
    const items = await request('/items?hostid=102')
    header.ok({ hostid: 102, name: 'current-host' })
    await shows('current-host')
    oldHeader.ok({ hostid: 101, name: 'obsolete-host' })
    oldItems.fail()
    await sleep(20)
    check(!text().includes('obsolete-host') && !text().includes('controlled failure'), 'stale host result')
    check(document.querySelector('[role=status]'), 'stale items cleared loading')
    items.fail()
    await shows('controlled failure')
    document.querySelector('[role=alert] button').click()
    ;(await request('/items?hostid=102', 1)).ok([item(202)])
    const first = await request('/history?itemids=202')
    button('6h').click()
    const second = await request('/history?itemids=202', 1)
    second.ok(point(202, 72))
    await shows('72')
    first.ok(point(202, 93))
    await sleep(20)
    check(first.signal.aborted && !text().includes('93'), 'stale history displayed')
    button('24h').click()
    ;(await request('/history?itemids=202', 2)).fail()
    await shows('controlled failure')
    button('Logs').click()
    ;(await request('/logs?hostid=102')).ok(log('first-page'), 42)
    await shows('first-page')
    button('Next').click()
    const oldPage = await request('/logs?hostid=102', 1)
    check(oldPage.url.includes('offset=20'), 'wrong second page')
    const filter = document.querySelector('select option[value=auth]').parentNode
    const change = (select, value) => {
      select.value = value
      select.dispatchEvent(new Event('change', { bubbles: true }))
    }
    change(filter, 'auth')
    const filtered = await request('/logs?hostid=102', 2)
    check(filtered.url.includes('source=auth') && filtered.url.includes('offset=0'), 'filter did not reset page')
    oldPage.fail()
    await sleep(20)
    check(!document.querySelector('[role=alert]') && document.querySelector('[role=status]'), 'stale logs cleared loading')
    filtered.ok(log('filtered-page'), 1)
    await shows('filtered-page')
    const page = async (next, offset, total = 42) => {
      check(next.url.endsWith('source=auth&offset=' + offset + '&limit=20'), 'page filters')
      const rows = Array.from({ length: Math.min(20, total - offset) }, (_, i) =>
        ({ ...log('row-' + (offset + i))[0], logid: offset + i + 1 }))
      next.ok(rows, total)
      await shows('row-' + offset)
      check(document.querySelectorAll('tbody tr').length === rows.length, 'row count')
    }
    change(filter, 'syslog')
    ;(await request('/logs?hostid=102', 3)).ok(null)
    await shows('No logs')
    change(filter, 'auth')
    ;(await request('/logs?hostid=102', 4)).ok(log('ready'), 42)
    await shows('ready')
    button('Next').click()
    const unavailable = await request('/logs?hostid=102', 5)
    unavailable.status(503)
    await shows('Logs are temporarily unavailable')
    check(button('Retry') && !text().includes('No logs') && !text().includes('/ 42'), 'error shown as data')
    change(document.querySelector('select[aria-label="Language"]'), 'ru')
    await shows('Журналы временно недоступны')
    check(button('Повторить') && !text().includes('Нет логов'), 'missing localized retry')
    change(document.querySelector('select[aria-label="Язык"]'), 'en')
    await shows('Logs are temporarily unavailable')
    button('Retry').click()
    const retry = await request('/logs?hostid=102', 6)
    check(retry.url === unavailable.url, 'retry changed filters')
    await page(retry, 20)
    let index = 7
    for (const [action, offset] of [['Next', 40], ['Prev', 20], ['Prev', 0]]) {
      button(action).click()
      await page(await request('/logs?hostid=102', index++), offset)
    }
    button('Next').click()
    const shrinking = await request('/logs?hostid=102', index++)
    shrinking.status(503)
    await shows('Logs are temporarily unavailable')
    button('Retry').click()
    const shrunk = await request('/logs?hostid=102', index++)
    check(shrunk.url === unavailable.url, 'retry lost second page')
    shrunk.ok(null, 12)
    await shows('No entries on this page')
    check(text().includes('0 / 12') && !text().includes('No logs') && !text().includes('21–12'), 'invalid empty page')
    change(document.querySelector('select[aria-label="Language"]'), 'ru')
    await shows('На этой странице нет записей')
    change(document.querySelector('select[aria-label="Язык"]'), 'en')
    await shows('No entries on this page')
    check(!button('Prev').disabled && button('Next').disabled, 'invalid page controls')
    button('Prev').click()
    await page(await request('/logs?hostid=102', index++), 0, 12)
    await shows('1–12 / 12')

    change(filter, 'syslog')
    for (const bad of [{ hostid: 101 }, { source: { name: 'auth' } }, { severity: { level: 1 } }]) {
      const invalid = await request('/logs?hostid=102', index++)
      invalid.ok([{ ...log('forbidden-row')[0], ...bad }], 1)
      await shows('Logs are temporarily unavailable')
      check(!text().includes('forbidden-row') && button('Retry'), 'invalid row rendered')
      button('Retry').click()
      await until(() => !document.querySelector('[role=alert]'), 'retry still showing error')
    }
    ;(await request('/logs?hostid=102', index++)).ok(log('recovered-row'), 42)
    await shows('recovered-row')
    button('Next').click()
    const lateTab = await request('/logs?hostid=102', index)
    button('Consumption').click()
    await shows('controlled failure')
    lateTab.status(401)
    await sleep(20)
    check(lateTab.signal.aborted && localStorage.getItem('omny-token'), 'late tab logged out')
    document.querySelector('[role=alert] button').click()
    const manual = await request('/history?itemids=202', 3)
    button('Auto').click()
    await until(() => tick, 'missing refresh timer')
    tick()
    check(requests.filter(r => r.url.startsWith('/history')).length === 4, 'overlapping refresh')
    manual.ok(point(202, 83))
    await shows('83')
    tick()
    const delayed = await request('/history?itemids=202', 4)
    button('Logs').click()
    const lateHost = await request('/logs?hostid=102', index + 1)
    navigate('/vms/103')
    ;(await request('/hosts/103')).ok({ hostid: 103, name: 'last-host' })
    ;(await request('/items?hostid=103')).ok([])
    await shows('last-host')
    lateHost.ok(log('obsolete log'), 42)
    delayed.fail()
    await sleep(20)
    check(lateHost.signal.aborted && !text().includes('obsolete log'), 'stale log host')
    check(!text().includes('metric-202') && !text().includes('controlled failure'), 'previous host data survived')
    check(requests.every(r => !r.url.startsWith('/history') || r.url.includes('itemids=202')), 'wrong item scope')
    for (const [oldId, newId, rejectOld] of [[104, 105, false], [106, 107, true]]) {
      navigate('/vms/' + oldId)
      const oldHost = await request('/hosts/' + oldId)
      const staleItems = await request('/items?hostid=' + oldId)
      navigate('/vms/' + newId)
      ;(await request('/hosts/' + newId)).ok({ hostid: newId, name: 'chosen-' + newId })
      ;(await request('/items?hostid=' + newId)).ok([item(newId)])
      ;(await request('/history?itemids=' + newId)).ok([])
      await shows('metric-' + newId)
      if (rejectOld) { oldHost.fail(); staleItems.fail() }
      else { oldHost.ok({ hostid: oldId, name: 'stale' }); staleItems.ok([item(oldId)]) }
      await sleep(20)
      check(text().includes('chosen-' + newId) && text().includes('metric-' + newId), 'late response replaced current selection')
      check(!text().includes('controlled failure') && !requests.some(r => r.url.startsWith('/history?itemids=' + oldId)), 'stale items fetched history')
    }

  } finally {
    window.fetch = fetch
    window.setInterval = originalInterval
  }
}
