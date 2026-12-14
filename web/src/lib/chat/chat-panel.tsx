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
import { Link } from '@tanstack/react-router'
import {
  ExternalLink,
  Headset,
  LoaderCircle,
  MessageCircleMore,
  Minus,
  RefreshCw,
} from 'lucide-react'
import { useEffect, useRef, type Ref } from 'react'
import { createPortal } from 'react-dom'
import { useTranslation } from 'react-i18next'

import { Button, buttonVariants } from '@/components/ui/button'
import type { AdtySite } from '@/lib/adty-site'
import { subsiteDocument } from '@/lib/subsite-document'
import { cn } from '@/lib/utils'

import { supportTelegramUrl } from './support-contact'
import { useChatSession, type RefreshSite } from './use-chat-session'

type Props = {
  frameRef?: Ref<HTMLIFrameElement>
  inlineTarget?: HTMLSpanElement | null
  site: AdtySite
  expired?: boolean
  signedIn: boolean
  payment: boolean
  onSupportPage: boolean
  refreshSite: RefreshSite
}

export function ChatPanel({
  frameRef,
  inlineTarget,
  site,
  expired = false,
  signedIn,
  payment,
  onSupportPage,
  refreshSite,
}: Props) {
  const { t } = useTranslation()
  const panel = useRef<HTMLElement>(null)
  const verified = expired ? undefined : site
  const contact =
    verified?.support_contact?.trim() || verified?.support_email?.trim()
  const telegram = supportTelegramUrl(verified, Boolean(subsiteDocument()))
  const {
    expanded,
    visible,
    state,
    failed,
    unread,
    container,
    launcher,
    connecting,
    hasFrame,
    open,
    minimize,
    connect,
  } = useChatSession(site, payment, refreshSite, expired)

  useEffect(() => {
    if (!visible) return
    const viewport = window.visualViewport
    const element = panel.current
    element?.focus({ preventScroll: true })
    if (!viewport || !element) return
    const resize = () => {
      element.style.setProperty('--chat-height', `${viewport.height}px`)
      element.style.setProperty('--chat-top', `${viewport.offsetTop}px`)
    }
    resize()
    viewport.addEventListener('resize', resize)
    viewport.addEventListener('scroll', resize)
    return () => {
      viewport.removeEventListener('resize', resize)
      viewport.removeEventListener('scroll', resize)
    }
  }, [visible])

  if (expired && !expanded) return null

  const trigger = !expired && (
    <Button
      type='button'
      size={onSupportPage ? 'sm' : 'icon'}
      variant={onSupportPage ? 'outline' : 'default'}
      ref={launcher}
      aria-label={t('Live chat')}
      title={t('Live chat')}
      aria-expanded={expanded}
      onClick={expanded ? minimize : open}
      className={
        onSupportPage
          ? 'relative h-8 rounded-full px-3.5'
          : cn(
              'bg-primary text-primary-foreground fixed right-4 bottom-[max(1rem,env(safe-area-inset-bottom))] z-40 grid size-13 place-items-center rounded-full shadow-lg ring-2 ring-white/90 transition-transform hover:scale-105 focus-visible:outline-2 focus-visible:outline-offset-4 motion-reduce:transition-none sm:right-6 sm:bottom-6',
              expanded && 'max-sm:hidden'
            )
      }
    >
      {expanded ? (
        <Minus aria-hidden='true' />
      ) : (
        <MessageCircleMore
          className={onSupportPage ? 'size-4' : 'size-7'}
          aria-hidden='true'
        />
      )}
      {onSupportPage && t('Live chat')}
      {!expanded && unread > 0 && (
        <span
          role='status'
          className='absolute -top-1 -right-1 min-w-5 rounded-full bg-red-600 px-1 text-xs leading-5 font-semibold text-white ring-2 ring-white'
        >
          {unread > 99 ? '99+' : unread}
        </span>
      )}
    </Button>
  )
  const ticketLabel = signedIn
    ? t('Submit ticket')
    : t('Sign in to submit a ticket')
  const ticketStyle = buttonVariants({
    variant: 'ghost',
    size: 'sm',
    className: 'ml-auto px-2 text-primary',
  })
  return (
    <div ref={container} hidden={payment}>
      {!onSupportPage && trigger}
      {onSupportPage &&
        inlineTarget &&
        !payment &&
        createPortal(trigger, inlineTarget)}
      {state !== 'idle' && (
        <section
          ref={panel}
          hidden={!visible}
          role='dialog'
          tabIndex={-1}
          aria-label={t('Live chat')}
          onKeyDown={(event) => {
            if (event.key === 'Escape') minimize()
          }}
          className={cn(
            'bg-background text-foreground ring-border fixed z-50 max-sm:z-60 flex flex-col overflow-hidden shadow-2xl ring-1 outline-none max-sm:inset-x-0 max-sm:top-[var(--chat-top,0px)] max-sm:h-[var(--chat-height,100dvh)] max-sm:pt-[env(safe-area-inset-top)] max-sm:pb-[env(safe-area-inset-bottom)] sm:right-6 sm:bottom-23 sm:max-h-[calc(100dvh-7rem)] sm:w-[400px] sm:rounded-2xl',
            !failed && 'sm:h-[680px]',
            !visible && 'hidden'
          )}
        >
          <div className='bg-muted/40 flex h-11 shrink-0 items-center gap-2 border-b pr-2 pl-4 text-sm font-medium'>
            <Headset aria-hidden='true' className='text-primary size-4' />
            <span className='truncate'>{t('Live chat')}</span>
            {onSupportPage ? (
              <a className={ticketStyle} onClick={minimize} href='#new-ticket'>
                {ticketLabel}
              </a>
            ) : (
              <Link
                className={ticketStyle}
                onClick={minimize}
                to='/support'
                hash='new-ticket'
                preload={false}
              >
                {ticketLabel}
              </Link>
            )}
            <Button
              variant='ghost'
              size='icon'
              aria-label={t('Minimize chat')}
              onClick={minimize}
            >
              <Minus aria-hidden='true' />
            </Button>
          </div>
          {failed && (
            <div className='flex min-h-0 flex-1 flex-col items-center gap-2 overflow-y-auto px-6 py-9 text-center text-sm'>
              <p role='alert' className='mt-auto text-base font-medium'>
                {t('Live chat is unavailable right now.')}
              </p>
              {contact && (
                <p className='text-muted-foreground wrap-anywhere'>{contact}</p>
              )}
              <div className='mt-3 mb-auto flex flex-wrap justify-center gap-2'>
                {telegram && (
                  <a
                    href={telegram}
                    target='_blank'
                    rel='noopener noreferrer'
                    className={buttonVariants({ variant: 'outline' })}
                  >
                    {t('Contact on Telegram')}
                    <ExternalLink aria-hidden='true' />
                  </a>
                )}
                <Button variant='brand' onClick={open}>
                  <RefreshCw aria-hidden='true' />
                  {t('Try again')}
                </Button>
              </div>
            </div>
          )}
          <div className='relative min-h-0 flex-1' hidden={failed}>
            {connecting && (
              <div
                role='status'
                className='text-muted-foreground absolute inset-0 flex items-center justify-center gap-2 text-sm'
              >
                <LoaderCircle
                  className='size-4 motion-safe:animate-spin'
                  aria-hidden='true'
                />
                {t('Connecting to support…')}
              </div>
            )}
            {hasFrame && (
              <iframe
                ref={frameRef}
                title={t('Live chat')}
                src={site.chat_origin}
                onLoad={(event) => connect(event.currentTarget)}
                referrerPolicy='no-referrer'
                // The independent HTTPS origin is mandatory (isChatOrigin). The SDK
                // needs its own storage; an opaque origin also breaks targetOrigin.
                // oxlint-disable-next-line react/iframe-missing-sandbox
                sandbox='allow-scripts allow-same-origin allow-popups'
                className={cn(
                  'h-full w-full border-0',
                  connecting && 'invisible'
                )}
              />
            )}
          </div>
        </section>
      )}
    </div>
  )
}
