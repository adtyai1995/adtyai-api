// Exercise the deployed bridge with controlled SDK callbacks, without a network or account.
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { runInNewContext } from 'node:vm'

const source = readFileSync(new URL('../../deploy/adty/chat/chat.js', import.meta.url), 'utf8')

function bootstrap(project = 'project_12_34_56') {
  const messages = []
  const commands = []
  const handlers = new Map()
  const port = { postMessage: (data) => messages.push(structuredClone(data)), close() {} }
  const window = {
    parent: {},
    addEventListener: (name, fn) => handlers.set(name, fn),
    removeEventListener: (name) => handlers.delete(name),
  }
  let script
  const document = {
    addEventListener() {},
    createElement: () => ({}),
    head: { appendChild: (element) => { script = element } },
  }
  runInNewContext(source, { window, document, location: { origin: 'https://chat.example.net' } })
  const init = handlers.get('message')
  const handshake = {
    data: { type: 'adty-chat', project },
    origin: 'https://shop.example.org',
    ports: [port],
  }
  init({ ...handshake, source: {} })
  assert.equal(script, undefined)
  init({ ...handshake, source: window.parent })
  function load() {
    window.__ssc = {}
    window.ssq = {
      push(name, arg) {
        commands.push(name)
        handlers.set(name, arg)
      },
    }
    script.onload()
  }
  return { script, window, port, messages, commands, handlers, load }
}

function frame() {
  const bridge = bootstrap()
  bridge.load()
  return bridge
}

// These controlled callbacks verify bridge ordering only; they cannot establish vendor visitor-ID rotation or account isolation.
test('no plugin for malformed IDs and no open or unread before clearUser acknowledgement', () => {
  const bad = bootstrap('project_1_2_3.js')
  assert.equal(bad.script, undefined)
  assert.deepEqual(bad.messages, ['failed'])
  const { commands, handlers, messages } = frame()
  handlers.get('onReady')()
  handlers.get('clearUser')({ status: 'ignored' })
  assert.deepEqual(commands, ['onReady', 'clearUser'])
  assert.deepEqual(messages, ['failed'])
})

test('report ready only after opening, forward counts without message bodies, and request cleanup on exit', () => {
  const { script, commands, handlers, messages, port } = frame()
  assert.equal(script.src, 'https://plugin-code.salesmartly.com/js/project_12_34_56.js')
  handlers.get('onReady')()
  handlers.get('clearUser')({ status: 'success' })
  assert.deepEqual(messages, [])
  handlers.get('chatOpen')({ status: 'success' })
  port.onmessage({ data: 'close' })
  handlers.get('onCloseChat')()
  handlers.get('onUnRead')({ num: 3, list: ['private'] })
  assert.deepEqual(messages, ['ready', { unread: 3 }])
  handlers.get('chatClose')({ status: 'success' })
  port.onmessage({ data: { open: 1 } })
  handlers.get('chatOpen')({ status: 'success' })
  assert.deepEqual(messages.at(-1), { state: 'ready', request: 1 })
  handlers.get('onCloseChat')()
  assert.deepEqual(messages.at(-1), { state: 'minimize', request: 1 })
  port.onmessage({ data: 'destroy' })
  handlers.get('clearUser')({ status: 'success' })
  // The complete SDK call list is anonymous, including on resume and teardown.
  assert.deepEqual(commands, [
    'onReady', 'clearUser', 'hideCloseIcon', 'hideUpload', 'onCloseChat', 'onUnRead',
    'chatOpen', 'chatClose', 'chatOpen', 'clearUser', 'onDestroy',
  ])
})

test('ignored reopen fails and a delayed close cannot minimize a later attempt', () => {
  const { commands, handlers, messages, port } = frame()
  handlers.get('onReady')()
  handlers.get('clearUser')({ status: 'success' })
  handlers.get('chatOpen')({ status: 'success' })
  port.onmessage({ data: 'close' })
  port.onmessage({ data: { open: 1 } })
  assert.equal(commands.at(-1), 'chatClose')
  handlers.get('chatClose')({ status: 'success' })
  handlers.get('chatOpen')({ status: 'success' })
  handlers.get('onCloseChat')()
  assert.deepEqual(messages, ['ready', { state: 'ready', request: 1 }])
  port.onmessage({ data: 'close' })
  handlers.get('chatClose')({ status: 'ignored' })
  port.onmessage({ data: { open: 2 } })
  handlers.get('chatOpen')({ status: 'ignored' })
  assert.deepEqual(messages.at(-1), { state: 'failed', request: 2 })
  assert.equal(commands.filter((command) => command === 'clearUser').length, 1)
})

test('minimizing during startup cannot display a stale open result', () => {
  const { commands, handlers, messages, port } = frame()
  port.onmessage({ data: 'close' })
  handlers.get('onReady')()
  handlers.get('clearUser')({ status: 'success' })
  assert.equal(commands.includes('chatOpen'), false)
  port.onmessage({ data: { open: 1 } })
  const interrupted = handlers.get('chatOpen')
  port.onmessage({ data: 'close' })
  port.onmessage({ data: { open: 2 } })
  handlers.get('chatClose')({ status: 'ignored' })
  interrupted({ status: 'ignored' })
  assert.deepEqual(messages, [])
  handlers.get('chatOpen')({ status: 'success' })
  assert.deepEqual(messages, [{ state: 'ready', request: 2 }])
  handlers.get('pagehide')({ persisted: true })
  handlers.get('clearUser')({ status: 'success' })
  port.onmessage({ data: { open: 3 } })
  assert.equal(commands.at(-1), 'onDestroy')
})

test('a script failure while paused is reported on the next visible request', () => {
  const { port, script, messages } = bootstrap()
  port.onmessage({ data: 'close' })
  script.onerror()
  assert.deepEqual(messages, [])
  port.onmessage({ data: { open: 1 } })
  assert.deepEqual(messages, [{ state: 'failed', request: 1 }])
})

test('missing plugin globals and an unsuccessful clearUser callback fail the active request', () => {
  const missing = bootstrap()
  const clearUserPending = frame()
  clearUserPending.handlers.get('onReady')()
  for (const bridge of [missing, clearUserPending]) {
    bridge.port.onmessage({ data: 'close' })
    bridge.port.onmessage({ data: { open: 1 } })
  }
  missing.script.onload()
  clearUserPending.handlers.get('clearUser')({ status: 'ignored' })
  for (const bridge of [missing, clearUserPending]) {
    assert.deepEqual(bridge.messages, [{ state: 'failed', request: 1 }])
    assert.equal(bridge.commands.includes('chatOpen'), false)
    assert.equal(bridge.handlers.has('onUnRead'), false)
  }
})

test('the ready plugin handles clearUser and opening, not the installation queue', () => {
  const { window, handlers, messages } = frame()
  const live = new Map()
  window.ssq = { push: (name, arg) => live.set(name, arg) }
  handlers.get('onReady')()
  assert.deepEqual([...live.keys()], ['clearUser'])
  live.get('clearUser')({ status: 'success' })
  assert.deepEqual(messages, [])
  live.get('chatOpen')({ status: 'failed' })
  assert.deepEqual(messages, ['failed'])
})

test('a late interrupted open cannot fail a legacy reopen or swallow its own close', () => {
  const { handlers, messages, port } = frame()
  handlers.get('onReady')()
  handlers.get('clearUser')({ status: 'success' })
  const interrupted = handlers.get('chatOpen')
  port.onmessage({ data: 'close' })
  port.onmessage({ data: 'open' })
  handlers.get('chatClose')({ status: 'ignored' })
  interrupted({ status: 'ignored' })
  assert.deepEqual(messages, [])
  handlers.get('chatOpen')({ status: 'success' })
  handlers.get('onCloseChat')()
  assert.deepEqual(messages, ['ready', 'minimize'])
})

test('a project script completing after teardown stops without opening a visitor', () => {
  const { load, port, messages, commands } = bootstrap()
  port.onmessage({ data: 'destroy' })
  load()
  assert.deepEqual(commands, ['onDestroy'])
  assert.deepEqual(messages, [])
})

test('teardown before SDK readiness stops the plugin without sending clearUser', () => {
  const { port, commands, handlers, messages } = frame()
  port.onmessage({ data: 'destroy' })
  handlers.get('onReady')()
  assert.deepEqual(commands, ['onReady', 'onDestroy'])
  assert.deepEqual(messages, [])
})

test('pagehide during clearUser callback finishes teardown before destroying the plugin', () => {
  const { commands, handlers, messages, port } = frame()
  handlers.get('onReady')()
  const clearUser = handlers.get('clearUser')
  handlers.get('pagehide')({ persisted: true })
  port.onmessage({ data: 'destroy' })
  clearUser({ status: 'success' })
  assert.deepEqual(commands, ['onReady', 'clearUser', 'onDestroy'])
  assert.deepEqual(messages, [])
})
