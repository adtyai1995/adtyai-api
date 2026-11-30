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
import { Lock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { isTranslationNotReadyMarker } from '@/lib/dashboard-text'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { formatDateTimeObject } from '@/lib/time'
import { cn } from '@/lib/utils'

import { TicketImage } from './ticket-image'
import {
  TICKET_AUTHOR_ROLE_LABELS,
  type TicketDetail,
  type TicketScope,
} from './ticket-types'

type TicketMessageWithTranslationMeta = TicketDetail['messages'][number] & {
  human_edited?: boolean
}

export function TicketMessageList(props: {
  detail: TicketDetail
  scope: TicketScope
  userId?: number
  terminal: boolean
  busy: boolean
  onRequestDeleteImage: (imageId: number) => void
}) {
  const { t } = useTranslation()
  const { detail, terminal } = props
  // Defense-in-depth: hide internal notes unless the viewer has note permission.
  const visibleMessages = detail.messages.filter(
    (message) => detail.can_note || message.visibility === 'public'
  )

  const renderedMessageIds = new Set(
    visibleMessages.map((message) => message.id)
  )
  const unattachedImages = (detail.images ?? []).filter(
    (image) =>
      (!image.message_id || !renderedMessageIds.has(image.message_id)) &&
      (detail.can_note || image.visibility === 'public')
  )

  return (
    <>
      <div className='flex flex-col gap-3'>
        {visibleMessages.map((message) => {
          const isInternal = message.visibility === 'internal'
          const isUnconfirmed =
            !message.author_role || message.author_role === 'unconfirmed'
          const isSupport =
            !isUnconfirmed && message.author_role !== 'customer'
          const rawRoleKey =
            TICKET_AUTHOR_ROLE_LABELS[message.author_role ?? ''] ??
            'Historical author role unconfirmed'
          const isCustomerView =
            props.scope === 'personal' ||
            props.scope === 'team' ||
            !detail.can_manage
          const roleLabel = t(
            isCustomerView && isSupport ? 'Support staff' : rawRoleKey
          )
          const messageImages = (detail.images ?? []).filter(
            (image) =>
              image.message_id === message.id &&
              (detail.can_note || image.visibility === 'public')
          )

          let cardTone = 'border-border bg-muted/20'
          if (isInternal) {
            cardTone = 'border-warning/35 bg-warning-soft/50'
          } else if (isUnconfirmed) {
            cardTone = 'border-border border-dashed bg-muted/35'
          } else if (isSupport) {
            cardTone = 'border-brand/20 bg-brand-soft/40'
          }

          const authorLabel =
            message.author_id > 0 || message.author_username
              ? formatUserIdentity(message.author_id, message.author_username)
              : ''
          const messageWithMeta: TicketMessageWithTranslationMeta = message
          const normalizedTranslationStatus =
            message.translation_status?.trim().toLowerCase() ?? ''
          const trimmedEnglish = message.english?.trim() ?? ''
          const hasReadyEnglish =
            normalizedTranslationStatus === 'ready' &&
            trimmedEnglish !== '' &&
            !isTranslationNotReadyMarker(trimmedEnglish)
          const showTranslationNotReady =
            !hasReadyEnglish &&
            (normalizedTranslationStatus !== '' || trimmedEnglish !== '')
          const showMachineTranslationDisclaimer =
            hasReadyEnglish && messageWithMeta.human_edited !== true

          return (
            <div
              key={message.id}
              className={cn(
                'flex flex-col gap-2.5 rounded-xl border p-4',
                cardTone
              )}
            >
              <div className='flex flex-wrap items-center justify-between gap-2 text-xs'>
                <div className='flex flex-wrap items-center gap-2'>
                  {isUnconfirmed ? (
                    <Badge
                      variant='secondary'
                      className='text-muted-foreground rounded-full text-[11px]'
                    >
                      {roleLabel}
                    </Badge>
                  ) : (
                    <span className='text-foreground font-medium'>
                      {roleLabel}
                    </span>
                  )}
                  {authorLabel && (
                    <span className='text-muted-foreground'>{authorLabel}</span>
                  )}
                  {isInternal && (
                    <Badge
                      variant='warning'
                      className='rounded-full text-[11px]'
                    >
                      <Lock className='size-3' aria-hidden='true' />
                      {t('Internal note')}
                    </Badge>
                  )}
                </div>
                <span className='text-muted-foreground tabular-nums'>
                  {formatDateTimeObject(new Date(message.created_at * 1000))}
                </span>
              </div>

              <p className='text-foreground text-sm leading-relaxed break-words whitespace-pre-wrap'>
                {message.body}
              </p>

              {hasReadyEnglish && (
                <div className='border-border/70 border-t pt-2'>
                  <p
                    lang='en'
                    className='text-muted-foreground text-sm leading-relaxed break-words whitespace-pre-wrap'
                  >
                    {trimmedEnglish}
                  </p>
                  {showMachineTranslationDisclaimer && (
                    <p className='text-muted-foreground/80 mt-1 text-xs'>
                      {t(
                        'AI machine translation for reference only; the Chinese original prevails.'
                      )}
                    </p>
                  )}
                </div>
              )}

              {showTranslationNotReady && (
                <p className='text-muted-foreground text-xs'>
                  {t('English is not ready')}
                </p>
              )}

              {messageImages.length > 0 && (
                <div className='flex flex-wrap gap-4 pt-1'>
                  {messageImages.map((image) => {
                    const canDelete = !terminal && Boolean(image.can_delete)
                    return (
                      <TicketImage
                        key={image.id}
                        ticketID={detail.ticket.id}
                        imageID={image.id}
                        grant={detail.image_grants?.[image.id]}
                        expiresAt={detail.image_grants_exp}
                        scope={props.scope}
                        userId={props.userId}
                        label={`${t('Image')} ${image.object_id || `#${image.id}`}`}
                        deleting={props.busy}
                        onDelete={
                          canDelete
                            ? () => props.onRequestDeleteImage(image.id)
                            : undefined
                        }
                      />
                    )
                  })}
                </div>
              )}
            </div>
          )
        })}
      </div>

      {unattachedImages.length > 0 && (
        <div className='border-border flex flex-col gap-2.5 rounded-xl border p-4'>
          <p className='text-muted-foreground text-xs font-medium'>
            {t('Attachments')}
          </p>
          <div className='flex flex-wrap gap-4'>
            {unattachedImages.map((image) => {
              const canDelete = !terminal && Boolean(image.can_delete)
              return (
                <TicketImage
                  key={image.id}
                  ticketID={detail.ticket.id}
                  imageID={image.id}
                  grant={detail.image_grants?.[image.id]}
                  expiresAt={detail.image_grants_exp}
                  scope={props.scope}
                  userId={props.userId}
                  label={`${t('Image')} ${image.object_id || `#${image.id}`}`}
                  deleting={props.busy}
                  onDelete={
                    canDelete
                      ? () => props.onRequestDeleteImage(image.id)
                      : undefined
                  }
                />
              )
            })}
          </div>
        </div>
      )}
    </>
  )
}
