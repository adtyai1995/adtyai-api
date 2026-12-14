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
import { useEffect } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'

import type { TicketPolicy } from './ticket-image-policy'
import {
  TICKET_UPLOAD_TOAST,
  useTicketSession,
  type FailedUpload,
} from './ticket-session'
import {
  validateDetailImages,
  type TicketDetail,
  type TicketScope,
} from './ticket-types'

export function TicketUploadFailures(props: {
  selected: number | null
  scope: TicketScope
  teamId?: number
  detail?: TicketDetail
  imagePolicy?: TicketPolicy
  busy: boolean
  onRetry: (batch: FailedUpload) => Promise<void>
}) {
  const { t } = useTranslation()
  const uploads = useTicketSession((state) => state.uploads)
  useEffect(() => {
    if (uploads.length) toast.dismiss(TICKET_UPLOAD_TOAST)
  }, [uploads])

  return uploads.map((batch) => {
    if (batch.scope === 'team' && props.teamId !== batch.teamId) return null
    const active =
      batch.ticketId === props.selected && props.scope === batch.scope
    if (active && !props.detail) return null
    const detail = active ? props.detail : undefined
    const canRetry =
      detail &&
      !['closed', 'resolved'].includes(detail.ticket.status) &&
      detail.actions?.some(
        (action) => action === 'reply' || action === 'upload_image'
      )
    const validationError =
      canRetry &&
      validateDetailImages(
        batch.files.map(({ file }) => file),
        detail,
        props.imagePolicy,
        t
      )
    const message = t(
      'Ticket created, but some images failed to upload ({{files}}): {{reason}}.',
      {
        files: batch.files.map(({ file }) => file.name).join(', '),
        reason: batch.reason,
      }
    )
    return (
      <div key={batch.ticketId} className='px-5 pt-4'>
        <Alert
          role={active ? 'alert' : 'status'}
          variant='destructive'
          className='gap-2'
        >
          <AlertDescription className='min-w-0 [overflow-wrap:anywhere]'>
            {batch.ticketNumber}: {message}
            {validationError && <p>{validationError}</p>}
          </AlertDescription>
          <div className='flex flex-wrap gap-2'>
            {!active && (
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={() => {
                  const hash = `#case-${batch.ticketId}${batch.scope === 'team' ? '-team' : ''}`
                  if (window.location.hash === hash) {
                    window.dispatchEvent(new HashChangeEvent('hashchange'))
                  } else {
                    window.location.hash = hash
                  }
                }}
              >
                {t('Open ticket')}
              </Button>
            )}
            {canRetry && (
              <Button
                type='button'
                size='sm'
                disabled={props.busy || Boolean(validationError)}
                onClick={() => void props.onRetry(batch)}
              >
                {t('Retry failed uploads')}
              </Button>
            )}
            <Button
              type='button'
              size='sm'
              variant='ghost'
              disabled={props.busy}
              onClick={() => {
                useTicketSession.setState((state) => ({
                  uploads: state.uploads.filter((entry) => entry !== batch),
                }))
              }}
            >
              {t('Dismiss')}
            </Button>
          </div>
        </Alert>
      </div>
    )
  })
}
