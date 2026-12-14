/*
Copyright (C) 2023-2026 QuantumNous

This program is free software: you can redistribute it and/or modify
it under the terms of the GNU Affero General Public License as
published by the Free Software Foundation, either version 3 of the
License, or (at your option) any later version.

This program is distributed in the hope that it will be useful,
but WITHOUT ANY WARRANTY; without even the implied warranty of
MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE. See the
GNU Affero General Public License for more details.

You should have received a copy of the GNU Affero General Public License
along with this program. If not, see <https://www.gnu.org/licenses/>.

For commercial licensing, please contact support@quantumnous.com
*/
import {
  useEffect,
  useEffectEvent,
  useLayoutEffect,
  useRef,
  useState,
} from 'react'

import type { AdtySite } from '@/lib/adty-site'
import { reloadDocument } from '@/lib/reload-document'

import { isChatOrigin, isSalesmartlyProject } from './config'

type State =
  | 'idle'
  | 'checking'
  | 'resuming'
  | 'loading'
  | 'ready'
  | 'blocked'
  | 'unavailable'
  | 'failed'
export type RefreshSite = (options: {
  cancelRefetch: boolean
  throwOnError?: true
}) => Promise<{ data: AdtySite | undefined }>

export function useChatSession(
  site: AdtySite,
  payment: boolean,
  refreshSite: RefreshSite,
  expired: boolean
) {
  const [expanded, setExpanded] = useState(false)
  const [state, setState] = useState<State>('idle')
  const [unread, setUnread] = useState(0)
  const port = useRef<MessagePort | null>(null)
  const attempt = useRef(0)
  const authorizedOpenAttempt = useRef<number | null>(null)
  const container = useRef<HTMLDivElement>(null)
  const launcher = useRef<HTMLButtonElement>(null)
  const origin = site.chat_origin ?? ''
  const project = site.salesmartly_project ?? ''
  const siteId = site.site_id
  const visible = expanded && !payment
  const visibleRef = useRef(visible)
  const readyRef = useRef(false)
  visibleRef.current = visible
  readyRef.current = visible && state === 'ready'
  const checking = state === 'checking' || state === 'resuming'
  const connecting = checking || state === 'loading'
  const active = connecting || state === 'ready' || state === 'blocked'
  const hasFrame = !expired && active && state !== 'checking'

  function open() {
    if (state === 'blocked') setState('resuming')
    else if (!active) setState('checking')
    setExpanded(true)
  }

  function minimize() {
    setExpanded(false)
    launcher.current?.focus()
  }

  function disconnect() {
    authorizedOpenAttempt.current = null
    port.current?.postMessage('destroy')
    port.current?.close()
    port.current = null
  }

  // Retire the conversation once per expiry. A failed opening check can
  // still offer local actions, but a retry must start with a fresh GET.
  const retire = useEffectEvent(() => {
    disconnect()
    setUnread(0)
    if (
      expanded &&
      (checking || state === 'blocked' || state === 'unavailable')
    ) {
      setState('unavailable')
    } else {
      setExpanded(false)
      setState('idle')
    }
  })
  useLayoutEffect(() => {
    if (expired) retire()
  }, [expired])

  // A frame that has not finished loading has no conversation to retain.
  // Never send it the project while hidden, including during payment.
  useLayoutEffect(() => {
    if (visible || !hasFrame) return
    if (!port.current) {
      setState('checking')
      return
    }
    authorizedOpenAttempt.current = null
    attempt.current++
    port.current.postMessage('close')
    setState('resuming')
  }, [visible, hasFrame])

  // The site check and the SDK acknowledgement share one opening deadline.
  useEffect(() => {
    if (!visible || !connecting) return
    const timeout = window.setTimeout(() => {
      authorizedOpenAttempt.current = null
      setState((current) => (current === 'resuming' ? 'blocked' : 'failed'))
    }, 15_000)
    return () => window.clearTimeout(timeout)
  }, [visible, connecting])

  useEffect(() => {
    if (!visible || !checking) return
    let cancelled = false
    // Compare the actual response: the parent may still be rendering the old
    // query result when refetch resolves. Never start a different project.
    // A user retry must not join an earlier GET that already timed out.
    void refreshSite({ cancelRefetch: true, throwOnError: true }).then(
      ({ data }) => {
        if (cancelled) return
        if (
          data?.chat_provider !== 'salesmartly' ||
          data.site_id !== siteId ||
          (data.chat_origin ?? '') !== origin ||
          (data.salesmartly_project ?? '') !== project
        ) {
          authorizedOpenAttempt.current = null
          setExpanded(false)
          setState('idle')
          return
        }
        if (!isSalesmartlyProject(project) || !isChatOrigin(origin)) {
          authorizedOpenAttempt.current = null
          setState('failed')
          return
        }
        authorizedOpenAttempt.current = attempt.current
        port.current?.postMessage({ open: attempt.current })
        setState('loading')
      },
      () => {
        // A failed check is not a shutdown. Keep a paused conversation for retry.
        if (!cancelled) {
          authorizedOpenAttempt.current = null
          setState(port.current ? 'blocked' : 'unavailable')
        }
      }
    )
    return () => {
      cancelled = true
    }
  }, [visible, checking, refreshSite, siteId, origin, project])

  useLayoutEffect(() => {
    function hide(event: PageTransitionEvent) {
      if (!event.persisted) return
      if (container.current) container.current.hidden = true
      disconnect()
    }
    function restore(event: PageTransitionEvent) {
      // A restored page may have missed a logout or a host reassignment.
      if (event.persisted) reloadDocument()
    }
    window.addEventListener('pagehide', hide)
    window.addEventListener('pageshow', restore)
    return () => {
      window.removeEventListener('pagehide', hide)
      window.removeEventListener('pageshow', restore)
      disconnect()
    }
  }, [])

  useLayoutEffect(() => {
    if (!active) disconnect()
  }, [active])

  function connect(frame: HTMLIFrameElement) {
    const receiver = frame.contentWindow
    if (!visible || state !== 'loading' || !receiver || port.current) {
      authorizedOpenAttempt.current = null
      setState('failed')
      return
    }
    // Only this frame receives the channel. No console URL, credentials or account data.
    const { port1, port2 } = new MessageChannel()
    attempt.current = 0
    authorizedOpenAttempt.current = 0
    port.current = port1
    port1.addEventListener('message', ({ data }) => {
      if (port.current !== port1) return
      if (Number.isSafeInteger(data?.unread) && data.unread >= 0) {
        if (data.unread > 0 || readyRef.current) setUnread(data.unread)
        return
      }
      const initial = typeof data === 'string'
      if ((initial ? 0 : data?.request) !== attempt.current) return
      const result = initial ? data : data?.state
      if (authorizedOpenAttempt.current !== attempt.current) return
      if (result === 'ready') {
        setState('ready')
        if (visibleRef.current) setUnread(0)
      } else if (result === 'failed') {
        authorizedOpenAttempt.current = null
        setState('failed')
      } else if (result === 'minimize') minimize()
    })
    port1.start()
    receiver.postMessage(
      { type: 'adty-chat', project },
      { targetOrigin: origin, transfer: [port2] }
    )
  }

  return {
    expanded,
    visible,
    state,
    failed:
      state === 'failed' || state === 'blocked' || state === 'unavailable',
    unread,
    container,
    launcher,
    connecting,
    hasFrame,
    open,
    minimize,
    connect,
  }
}
