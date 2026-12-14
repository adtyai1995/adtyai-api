// Serve on the dedicated chat origin only. The server restricts frame-ancestors.
'use strict'

function initialize(event) {
  if (
    window.parent === window ||
    event.source !== window.parent ||
    !event.origin.startsWith('https://') ||
    event.origin === location.origin ||
    event.data?.type !== 'adty-chat' ||
    event.ports.length !== 1
  ) {
    return
  }

  window.removeEventListener('message', initialize)
  const port = event.ports[0]
  const project = event.data.project
  if (
    typeof project !== 'string' ||
    project.length > 96 ||
    !/^project_[0-9]+_[0-9]+_[0-9]+$/.test(project)
  ) {
    port.postMessage('failed')
    return
  }

  let destroyed = false
  let phase = 'initializing'
  // Legacy opens all use wire ID 0. Each attempt still needs its own identity.
  let requested = { id: 0 }
  let pendingCloseEvents = 0

  function notify(state) {
    if (destroyed || requested === null) return
    const { id } = requested
    port.postMessage(id === 0 ? state : { state, request: id })
  }

  function failInitialization() {
    // The parent ignores earlier requests, including failures sent while hidden.
    phase = 'failed'
    notify('failed')
  }

  function stopPlugin() {
    window.ssq?.push('onDestroy')
  }

  function destroy() {
    if (destroyed) return
    destroyed = true
    port.close()
    // An in-flight clearUser callback will finish SDK teardown.
    if (phase === 'clearing-user') return
    if (phase === 'initializing') return stopPlugin()
    window.ssq?.push('clearUser', stopPlugin)
  }
  window.addEventListener('pagehide', destroy, { once: true })
  document.addEventListener('keydown', (e) => {
    if (e.key === 'Escape') notify('minimize')
  })

  function openChat() {
    if (destroyed || requested === null) return
    if (phase === 'failed') return notify('failed')
    if (phase !== 'closed') return
    const attempt = requested
    phase = 'opening'
    window.ssq.push('chatOpen', ({ status }) => {
      if (destroyed || requested !== attempt || phase !== 'opening') return
      phase = status === 'success' ? 'open' : 'closed'
      notify(phase === 'open' ? 'ready' : 'failed')
    })
  }

  port.onmessage = ({ data }) => {
    if (destroyed) return
    if (data === 'destroy') return destroy()
    if (data === 'open' || (Number.isSafeInteger(data?.open) && data.open > 0)) {
      requested = { id: data === 'open' ? 0 : data.open }
      openChat()
    } else if (data === 'close') {
      requested = null
      if (phase !== 'opening' && phase !== 'open') return
      phase = 'closing'
      pendingCloseEvents++
      // Serialize a rapid reopen behind the SDK close, including after payment.
      window.ssq.push('chatClose', ({ status }) => {
        if (destroyed) return
        if (status === 'ignored' && pendingCloseEvents) pendingCloseEvents--
        phase = 'closed'
        openChat()
      })
    }
  }

  function afterClearUser({ status }) {
    if (destroyed) return stopPlugin()
    if (status !== 'success') return failInitialization()
    phase = 'closed'
    window.ssq.push('hideCloseIcon')
    window.ssq.push('hideUpload', ['video', 'document'])
    window.ssq.push('onCloseChat', () => {
      // The SDK may deliver a programmatic close event after the next open.
      if (pendingCloseEvents) {
        pendingCloseEvents--
        return
      }
      if (phase !== 'open') return
      phase = 'closed'
      notify('minimize')
    })
    window.ssq.push('onUnRead', ({ num }) => {
      if (!destroyed && Number.isSafeInteger(num) && num >= 0) {
        port.postMessage({ unread: num })
      }
    })
    openChat()
  }

  const script = document.createElement('script')
  script.src = `https://plugin-code.salesmartly.com/js/${project}.js`
  script.onerror = failInitialization
  script.onload = () => {
    if (destroyed) return stopPlugin()
    if (!window.ssq || !window.__ssc) return failInitialization()
    window.__ssc.setting = { hideIcon: true }
    window.ssq.push('onReady', () => {
      if (destroyed) return
      // clearUser clears SDK login identity; it does not document anonymous-visitor rotation.
      // Do not treat this as account-history isolation.
      phase = 'clearing-user'
      window.ssq.push('clearUser', afterClearUser)
    })
  }
  document.head.appendChild(script)
}

window.addEventListener('message', initialize)
