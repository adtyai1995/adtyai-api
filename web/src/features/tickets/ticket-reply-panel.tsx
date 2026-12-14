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
import { ImagePlus, Lock, Send } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'

import type { TicketPolicy } from './ticket-image-policy'
import {
  formatTicketFileSize,
  TICKET_COMMON_REPLIES,
  TICKET_IMAGE_ACCEPT,
  type TicketDetail,
} from './ticket-types'

export function TicketReplyPanel(props: {
  detail: TicketDetail
  userId?: number
  terminal: boolean
  busy: boolean
  reply: string
  note: string
  effectiveImageMessage: number
  imagePolicy?: TicketPolicy
  onReplyChange: (value: string) => void
  onNoteChange: (value: string) => void
  onImageMessageChange: (messageId: number) => void
  onSubmitReply: () => Promise<void>
  onSubmitNote: () => Promise<void>
  onUploadImages: (files: File[]) => Promise<void>
}) {
  const { t } = useTranslation()
  const { detail, terminal } = props
  const allowed = (action: string) => detail.actions?.includes(action) === true
  const canReply = !terminal && allowed('reply')
  const canNote = !terminal && Boolean(detail.can_note) && allowed('note')
  const capacity = detail.image_capacity
  const full =
    capacity && (capacity.remaining_count <= 0 || capacity.remaining_bytes <= 0)
  const canUploadImage =
    !terminal &&
    (allowed('reply') ||
      allowed('upload_image') ||
      allowed('note') ||
      Boolean(detail.can_manage))

  const authorMessages = detail.messages.filter(
    (message) => message.author_id === props.userId
  )

  return (
    <>
      {allowed('reply') && (
        <div className='border-border flex flex-col gap-3 rounded-xl border p-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <Label htmlFor='ticket-reply-input' className='text-sm font-medium'>
              {t('Reply')}
            </Label>
            {detail.can_manage && (
              <NativeSelect
                aria-label={t('Common replies')}
                size='sm'
                value=''
                onChange={(event) => {
                  if (event.target.value) {
                    props.onReplyChange(t(event.target.value))
                  }
                }}
              >
                <NativeSelectOption value=''>
                  {t('Common replies')}
                </NativeSelectOption>
                {TICKET_COMMON_REPLIES.map((key) => (
                  <NativeSelectOption key={key} value={key}>
                    {t(key)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            )}
          </div>
          <Textarea
            id='ticket-reply-input'
            rows={3}
            disabled={terminal}
            aria-label={t('Reply')}
            placeholder={t('Write a reply...')}
            value={props.reply}
            onChange={(event) => props.onReplyChange(event.target.value)}
          />
          <div className='flex justify-end'>
            <Button
              type='button'
              variant='brand'
              className='rounded-full px-5'
              disabled={!canReply || props.busy || props.reply.trim() === ''}
              onClick={() => {
                if (!canReply) return
                void props.onSubmitReply()
              }}
            >
              <Send className='size-3.5' aria-hidden='true' />
              {t('Reply')}
            </Button>
          </div>
        </div>
      )}

      {Boolean(detail.can_note) && allowed('note') && (
        <div className='border-warning/35 bg-warning-soft/30 flex flex-col gap-3 rounded-xl border p-4'>
          <Label
            htmlFor='ticket-note-input'
            className='flex items-center gap-1.5 text-sm font-medium'
          >
            <Lock className='text-warning size-3.5' aria-hidden='true' />
            {t('Internal note')}
          </Label>
          <Textarea
            id='ticket-note-input'
            rows={2}
            disabled={terminal}
            aria-label={t('Internal note')}
            placeholder={t('Internal note visible only to support staff...')}
            value={props.note}
            onChange={(event) => props.onNoteChange(event.target.value)}
          />
          <div className='flex justify-end'>
            <Button
              type='button'
              variant='outline'
              className='rounded-full px-4'
              disabled={!canNote || props.busy || props.note.trim() === ''}
              onClick={() => {
                if (!canNote) return
                void props.onSubmitNote()
              }}
            >
              {t('Internal note')}
            </Button>
          </div>
        </div>
      )}

      {canUploadImage && (
        <div className='border-border flex flex-col gap-2.5 rounded-xl border p-4'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <span className='flex items-center gap-1.5 text-xs font-medium'>
              <ImagePlus className='size-3.5' aria-hidden='true' />
              {t('Upload image')}
            </span>
            {(capacity || props.imagePolicy) && (
              <span
                className='text-muted-foreground text-xs tabular-nums'
                id='ticket-image-limit'
                title={capacity && `${capacity.remaining_bytes} B`}
              >
                {capacity &&
                  t('Images remaining: {{images}} · Space left: {{size}}', {
                    images: capacity.remaining_count,
                    size: formatTicketFileSize(capacity.remaining_bytes),
                  })}
                {!capacity &&
                  props.imagePolicy &&
                  t('Images used {{used}}/{{max}}', {
                    used: detail.images?.length ?? 0,
                    max: props.imagePolicy.max_count,
                  })}
                {props.imagePolicy && (
                  <>
                    {' '}
                    ·{' '}
                    {t('Max per image: {{size}}', {
                      size: formatTicketFileSize(props.imagePolicy.max_bytes),
                    })}
                  </>
                )}
              </span>
            )}
          </div>
          <div className='grid gap-2.5 sm:grid-cols-2'>
            <div className='flex flex-col gap-1'>
              <Label htmlFor='ticket-image-message' className='text-xs'>
                {t('Attach image to message')}
              </Label>
              <NativeSelect
                id='ticket-image-message'
                className='w-full'
                disabled={terminal}
                value={props.effectiveImageMessage}
                onChange={(event) =>
                  props.onImageMessageChange(Number(event.target.value))
                }
              >
                <NativeSelectOption value={0}>
                  {t('Attach directly to ticket')}
                </NativeSelectOption>
                {authorMessages.map((message) => (
                  <NativeSelectOption value={message.id} key={message.id}>
                    #{message.id} ·{' '}
                    {message.visibility === 'internal' &&
                      `${t('Internal note')} · `}
                    {message.body.slice(0, 60)}
                  </NativeSelectOption>
                ))}
              </NativeSelect>
            </div>
            <div className='flex flex-col gap-1'>
              <Label htmlFor='ticket-image' className='text-xs'>
                {t('Image')}
              </Label>
              <Input
                id='ticket-image'
                type='file'
                multiple
                accept={TICKET_IMAGE_ACCEPT}
                disabled={terminal || props.busy || full}
                aria-describedby={
                  capacity || props.imagePolicy
                    ? 'ticket-image-limit'
                    : undefined
                }
                onChange={(event) => {
                  const files = [...(event.target.files ?? [])]
                  event.target.value = ''
                  if (files.length === 0) return
                  void props.onUploadImages(files)
                }}
              />
            </div>
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Mask API keys, emails, verification codes and payment secrets before uploading. PNG, JPEG and WebP only.'
            )}
          </p>
        </div>
      )}
    </>
  )
}
