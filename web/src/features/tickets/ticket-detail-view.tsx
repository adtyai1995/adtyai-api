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
import { ArrowLeft, RefreshCw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { useGroupDisplay } from '@/hooks/use-group-display'
import { ChatAction } from '@/lib/chat/chat-action'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { formatDateTimeObject } from '@/lib/time'
import { parsePositiveIntId } from '@/lib/url-validation'

import { TicketActivityLog } from './ticket-activity-log'
import { TicketPriorityPill, TicketStatusPill } from './ticket-badges'
import type { TicketPolicy } from './ticket-image-policy'
import { TicketMessageList } from './ticket-message-list'
import { TicketReplyPanel } from './ticket-reply-panel'
import {
  formatTicketNumber,
  formatTicketShortTime,
  TICKET_PRIORITIES,
  TICKET_TYPES,
  type TicketDetail,
  type TicketScope,
} from './ticket-types'

export function TicketDetailView(props: {
  scope: TicketScope
  userId?: number
  detail: TicketDetail | undefined
  isPending: boolean
  isError: boolean
  denied: boolean
  onShowPersonal?: () => void
  isFetching: boolean
  imagePolicy?: TicketPolicy
  busy: boolean
  error: string
  reply: string
  note: string
  assignee: string
  effectiveImageMessage: number
  onBack: () => void
  onRefresh: () => void
  onReplyChange: (value: string) => void
  onNoteChange: (value: string) => void
  onAssigneeChange: (value: string) => void
  onImageMessageChange: (messageId: number) => void
  onSubmitReply: () => Promise<void>
  onSubmitNote: () => Promise<void>
  onUpdateStatus: (
    status: string,
    assigneeId?: number,
    nextPriority?: string
  ) => Promise<void>
  onUploadImages: (files: File[]) => Promise<void>
  onDeleteImage: (imageId: number) => Promise<void>
}) {
  const { t } = useTranslation()
  const { name: groupName } = useGroupDisplay()
  const [confirmDeleteImageId, setConfirmDeleteImageId] = useState<
    number | null
  >(null)

  const detail = props.detail
  const allowed = (action: string) => detail?.actions?.includes(action) === true
  const terminal =
    detail?.ticket.status === 'closed' || detail?.ticket.status === 'resolved'
  const parsedAssigneeId = parsePositiveIntId(props.assignee)

  const rawRelatedGroup = (detail?.ticket.related_group || '').trim()
  let displayRelatedGroup = ''
  if (rawRelatedGroup === 'auto') {
    displayRelatedGroup = t('Auto')
  } else if (rawRelatedGroup) {
    displayRelatedGroup = groupName(rawRelatedGroup)
  }

  const relatedEntries = detail
    ? Object.entries({
        [t('Business reference')]: detail.ticket.related_ref,
        [t('Model')]: detail.ticket.related_model,
        [t('Group')]: displayRelatedGroup,
        [t('Error')]: detail.ticket.related_error,
        [t('Request time')]:
          detail.ticket.related_at &&
          formatDateTimeObject(new Date(detail.ticket.related_at * 1000)),
      }).filter(([, value]) => Boolean(value))
    : []

  const statusActionEntries = detail
    ? Object.entries({
        pending_assignment: 'Ticket status pending assignment',
        in_progress: 'Ticket status in progress',
        waiting_user: 'Ticket status waiting user',
        waiting_internal: 'Ticket status waiting internal',
        resolve: detail.can_manage
          ? 'Ticket status resolved'
          : 'Confirm ticket resolved',
        close: 'Ticket status closed',
        reopen: detail.can_manage ? 'Reopen ticket' : 'Request ticket continue',
      }).filter(([action]) => allowed(action))
    : []

  return (
    <div className='flex flex-col'>
      <div className='border-border flex flex-wrap items-center justify-between gap-3 border-b px-5 py-3.5'>
        <Button
          type='button'
          variant='ghost'
          size='sm'
          className='-ml-2 rounded-full'
          onClick={props.onBack}
        >
          <ArrowLeft className='size-4' aria-hidden='true' />
          {t('Back to ticket list')}
        </Button>
        <div className='flex flex-wrap items-center gap-2'>
          {(props.scope === 'personal' || props.scope === 'team') && (
            <ChatAction />
          )}
          {detail && (
            <>
              <TicketPriorityPill priority={detail.ticket.priority} />
              <TicketStatusPill
                status={detail.ticket.status}
                assigneeId={detail.ticket.assignee_id}
              />
            </>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='rounded-full px-3.5'
            disabled={props.isFetching}
            onClick={props.onRefresh}
          >
            <RefreshCw
              className={
                props.isFetching ? 'size-3.5 animate-spin' : 'size-3.5'
              }
              aria-hidden='true'
            />
            {t('Refresh')}
          </Button>
        </div>
      </div>

      {props.isPending && (
        <div className='p-6'>
          <LoadingState />
        </div>
      )}

      {props.isError && (
        <div className='p-6'>
          <ErrorState
            className={detail ? 'min-h-0 p-0' : undefined}
            title={
              props.denied
                ? t('No permission to perform this action')
                : undefined
            }
            onRetry={props.onRefresh}
            action={
              props.onShowPersonal && (
                <Button type='button' size='sm' onClick={props.onShowPersonal}>
                  {t('My tickets')}
                </Button>
              )
            }
          />
        </div>
      )}

      {detail && (
        <div className='flex flex-col gap-5 p-5'>
          <div className='flex flex-col gap-2'>
            <h2 className='text-foreground text-lg leading-snug font-semibold break-words'>
              {detail.ticket.title}
            </h2>
            <div className='text-muted-foreground flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs'>
              <span className='font-mono'>
                {formatTicketNumber(detail.ticket)}
              </span>
              <span>·</span>
              <span>{t(TICKET_TYPES[detail.ticket.type] ?? 'Other')}</span>
              {detail.ticket.created_at ? (
                <>
                  <span>·</span>
                  <span className='tabular-nums'>
                    {formatTicketShortTime(detail.ticket.created_at)}
                  </span>
                </>
              ) : null}
              {detail.can_manage && (
                <>
                  <span>·</span>
                  <span className='tabular-nums'>
                    {t('Submitter')}:{' '}
                    {formatUserIdentity(
                      detail.ticket.user_id,
                      detail.ticket.username
                    )}
                  </span>
                  {detail.ticket.assignee_id ? (
                    <>
                      <span>·</span>
                      <span className='tabular-nums'>
                        {t('Ticket assignee')}:{' '}
                        {formatUserIdentity(
                          detail.ticket.assignee_id,
                          detail.ticket.assignee_username
                        )}
                      </span>
                    </>
                  ) : null}
                  <span>·</span>
                  <span>
                    {t('Site ID')} {detail.ticket.site_id}
                  </span>
                  {detail.ticket.team_id > 0 && (
                    <>
                      <span>·</span>
                      <span>
                        {t('Team ID')} {detail.ticket.team_id}
                      </span>
                    </>
                  )}
                </>
              )}
              {detail.ticket.team_shared && (
                <Badge variant='secondary' className='rounded-full text-[11px]'>
                  {t('Team tickets')}
                </Badge>
              )}
            </div>
          </div>

          {props.scope === 'personal' && detail.ticket.type === 'complaint' && (
            <p className='text-foreground text-sm font-medium'>
              {t(
                'Only you and platform support can see this complaint. Site staff cannot see it.'
              )}
            </p>
          )}

          {relatedEntries.length > 0 && (
            <dl className='bg-muted/30 border-border grid gap-2 rounded-xl border p-3.5 text-xs sm:grid-cols-2 lg:grid-cols-3'>
              {relatedEntries.map(([label, value]) => (
                <div key={label} className='flex flex-col gap-0.5'>
                  <dt className='text-muted-foreground'>{label}</dt>
                  <dd className='font-mono break-all'>{String(value)}</dd>
                </div>
              ))}
            </dl>
          )}

          {((detail.can_manage && (allowed('assign') || !terminal)) ||
            statusActionEntries.length > 0) && (
            <div className='bg-muted/25 border-border flex flex-col gap-3 rounded-xl border p-4'>
              {detail.can_manage && (allowed('assign') || !terminal) && (
                <div className='flex flex-wrap items-end gap-3'>
                  {allowed('assign') && (
                    <div className='flex min-w-[220px] flex-1 flex-wrap items-end gap-2'>
                      <div className='flex min-w-[180px] flex-1 flex-col gap-1'>
                        <Label htmlFor='ticket-assignee' className='text-xs'>
                          {t('Ticket assignee')}
                        </Label>
                        <NativeSelect
                          id='ticket-assignee'
                          className='w-full'
                          value={
                            props.assignee ||
                            String(detail.ticket.assignee_id || '')
                          }
                          onChange={(event) =>
                            props.onAssigneeChange(event.target.value)
                          }
                        >
                          <NativeSelectOption value=''>
                            {t('Unassigned')}
                          </NativeSelectOption>
                          {(detail.ticket.assignee_id ?? 0) > 0 &&
                            !detail.assignees?.some(
                              (handler) =>
                                handler.id === detail.ticket.assignee_id
                            ) && (
                              <NativeSelectOption
                                value={detail.ticket.assignee_id}
                                disabled
                              >
                                {formatUserIdentity(
                                  detail.ticket.assignee_id,
                                  detail.ticket.assignee_username
                                )}
                              </NativeSelectOption>
                            )}
                          {detail.assignees?.map((handler) => (
                            <NativeSelectOption
                              key={handler.id}
                              value={handler.id}
                            >
                              {formatUserIdentity(handler.id, handler.username)}
                              {handler.display_name &&
                              handler.display_name !== handler.username
                                ? ` (${handler.display_name})`
                                : ''}
                            </NativeSelectOption>
                          ))}
                        </NativeSelect>
                      </div>
                      <Button
                        type='button'
                        size='sm'
                        variant='outline'
                        className='rounded-full'
                        disabled={props.busy || parsedAssigneeId === null}
                        onClick={() => {
                          if (!detail.can_manage || parsedAssigneeId === null) {
                            return
                          }
                          void props.onUpdateStatus('', parsedAssigneeId)
                        }}
                      >
                        {detail.ticket.assignee_id
                          ? t('Transfer ticket')
                          : t('Assign ticket')}
                      </Button>
                    </div>
                  )}

                  {!terminal && (
                    <div className='flex flex-col gap-1'>
                      <Label
                        htmlFor='ticket-current-priority'
                        className='text-xs'
                      >
                        {t('Priority')}
                      </Label>
                      <NativeSelect
                        id='ticket-current-priority'
                        disabled={terminal || props.busy}
                        value={detail.ticket.priority || 'normal'}
                        onChange={(event) => {
                          if (!detail.can_manage || terminal) return
                          void props.onUpdateStatus(
                            '',
                            undefined,
                            event.target.value
                          )
                        }}
                      >
                        {Object.entries(TICKET_PRIORITIES).map(
                          ([value, label]) => (
                            <NativeSelectOption value={value} key={value}>
                              {t(label)}
                            </NativeSelectOption>
                          )
                        )}
                      </NativeSelect>
                    </div>
                  )}
                </div>
              )}

              {statusActionEntries.length > 0 && (
                <div className='flex flex-wrap items-center gap-2'>
                  {statusActionEntries.map(([action, label]) => (
                    <Button
                      key={action}
                      type='button'
                      size='sm'
                      variant='outline'
                      className='rounded-full'
                      disabled={props.busy}
                      onClick={() => {
                        if (!allowed(action)) return
                        void props.onUpdateStatus(action)
                      }}
                    >
                      {t(label)}
                    </Button>
                  ))}
                </div>
              )}
            </div>
          )}

          <TicketMessageList
            detail={detail}
            scope={props.scope}
            userId={props.userId}
            terminal={terminal}
            busy={props.busy}
            onRequestDeleteImage={setConfirmDeleteImageId}
          />

          <TicketReplyPanel
            detail={detail}
            userId={props.userId}
            terminal={terminal}
            busy={props.busy}
            reply={props.reply}
            note={props.note}
            effectiveImageMessage={props.effectiveImageMessage}
            imagePolicy={props.imagePolicy}
            onReplyChange={props.onReplyChange}
            onNoteChange={props.onNoteChange}
            onImageMessageChange={props.onImageMessageChange}
            onSubmitReply={props.onSubmitReply}
            onSubmitNote={props.onSubmitNote}
            onUploadImages={props.onUploadImages}
          />

          <TicketActivityLog detail={detail} />

          {props.error && (
            <p role='alert' className='text-destructive text-sm'>
              {props.error}
            </p>
          )}
        </div>
      )}

      <ConfirmDialog
        open={confirmDeleteImageId !== null}
        onOpenChange={(open) => {
          if (!open) setConfirmDeleteImageId(null)
        }}
        title={t('Delete image')}
        desc={t(
          'Are you sure you want to delete this attachment? This action cannot be undone.'
        )}
        confirmText={t('Delete image')}
        destructive
        isLoading={props.busy}
        handleConfirm={() => {
          if (confirmDeleteImageId === null) return
          const targetId = confirmDeleteImageId
          setConfirmDeleteImageId(null)
          void props.onDeleteImage(targetId)
        }}
      />
    </div>
  )
}
