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
import { AlertTriangle, ExternalLink } from 'lucide-react'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { useStatus } from '@/hooks/use-status'
import { formatShanghaiUnix } from '@/lib/dayjs'
import { ROLE, isPureSiteOwnerAccount } from '@/lib/roles'
import { cn } from '@/lib/utils'
import { useAuthStore } from '@/stores/auth-store'

import {
  buildSiteCloseAckKey,
  formatClosingCountdown,
  readSiteCloseAck,
  resolveClosingSiteInfo,
  writeSiteCloseAck,
} from '../lib/site-closing-notice-utils'

export function SiteClosingBanner(props: {
  className?: string
  onOpenDetails?: () => void
}) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const info = resolveClosingSiteInfo(status?.adty_site)
  const [nowMs, setNowMs] = useState(() => Date.now())

  useEffect(() => {
    if (!info) return
    const timer = window.setInterval(() => setNowMs(Date.now()), 60_000)
    return () => window.clearInterval(timer)
  }, [info])

  if (!info) return null

  const formattedTime = formatShanghaiUnix(info.closeExecuteAt)
  const countdown = formatClosingCountdown(info.closeExecuteAt, nowMs, t)

  return (
    <div
      role='status'
      className={cn(
        'border-warning/30 bg-warning/10 text-foreground flex flex-wrap items-center justify-between gap-2 border-b px-4 py-2 text-xs sm:text-sm',
        props.className
      )}
    >
      <div className='flex min-w-0 items-center gap-2'>
        <AlertTriangle
          className='text-warning size-4 shrink-0'
          aria-hidden='true'
        />
        <span className='font-medium'>{t('Site scheduled to close')}</span>
        <span className='text-muted-foreground'>
          {t('Closes in {{countdown}} ({{time}})', {
            countdown,
            time: formattedTime,
          })}
        </span>
      </div>
      <div className='flex shrink-0 items-center gap-2'>
        {props.onOpenDetails && (
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='h-7 px-2.5 text-xs'
            onClick={props.onOpenDetails}
          >
            {t('View details')}
          </Button>
        )}
        {info.mainSiteUrl && (
          <a
            href={info.mainSiteUrl}
            target='_blank'
            rel='noopener noreferrer'
            className='text-primary inline-flex items-center gap-1 text-xs font-medium underline underline-offset-2'
          >
            {t('Go to main site')}
            <ExternalLink className='size-3' aria-hidden='true' />
          </a>
        )}
      </div>
    </div>
  )
}

export function SiteClosingConfirmDialog(props: {
  forceOpen?: boolean
  onForceOpenChange?: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const { status } = useStatus()
  const user = useAuthStore((state) => state.auth.user)
  const info = resolveClosingSiteInfo(status?.adty_site)
  const [ackedKey, setAckedKey] = useState<string>('')

  const shouldPromptCustomer = Boolean(
    info &&
    user &&
    user.id > 0 &&
    user.role < ROLE.ADMIN &&
    !isPureSiteOwnerAccount(user) &&
    (user.staff_site_id ?? 0) === 0
  )
  const ackKey =
    info && user?.id
      ? buildSiteCloseAckKey(info.siteId, info.closeRevision, user.id)
      : ''
  const alreadyAcked =
    !ackKey || ackedKey === ackKey || readSiteCloseAck(ackKey)
  const open = Boolean(
    info && (props.forceOpen || (shouldPromptCustomer && !alreadyAcked))
  )

  if (!info) return null

  const formattedTime = formatShanghaiUnix(info.closeExecuteAt)

  const handleConfirm = () => {
    if (ackKey) {
      writeSiteCloseAck(ackKey)
      setAckedKey(ackKey)
    }
    props.onForceOpenChange?.(false)
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(next) => {
        if (!next) handleConfirm()
      }}
      title={t('Site closing notice (Revision {{revision}})', {
        revision: info.closeRevision,
      })}
      description={t(
        'This site is scheduled to close on {{time}} (Beijing time). Please review the migration details below.',
        { time: formattedTime }
      )}
      contentClassName='sm:max-w-lg'
      contentHeight='auto'
      footer={
        <div className='flex items-center justify-end gap-2'>
          {info.mainSiteUrl && (
            <a
              href={info.mainSiteUrl}
              target='_blank'
              rel='noopener noreferrer'
              className='text-primary mr-auto inline-flex items-center gap-1 text-sm font-medium underline underline-offset-2'
            >
              {t('Go to main site')}
              <ExternalLink className='size-3.5' aria-hidden='true' />
            </a>
          )}
          <Button type='button' onClick={handleConfirm}>
            {t('I understand')}
          </Button>
        </div>
      }
    >
      <div className='space-y-3 text-sm'>
        <ul className='text-muted-foreground list-disc space-y-2 pl-5'>
          <li>
            {t(
              'Your account balance and historical order records will be preserved and migrated to the main site.'
            )}
          </li>
          <li>
            {t(
              'All existing API keys on this site will expire when the site closes. Please create new keys on the main site.'
            )}
          </li>
          <li>
            {t('Team agreement discounts will reset to 1.0x after migration.')}
          </li>
        </ul>
        {info.mainSiteUrl && (
          <div className='bg-muted/40 rounded-lg border px-3 py-2 text-xs'>
            <span className='text-muted-foreground'>
              {t('Main site address')}:{' '}
            </span>
            <span className='font-mono break-all'>{info.mainSiteUrl}</span>
          </div>
        )}
      </div>
    </Dialog>
  )
}
