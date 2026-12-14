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
import { ChevronDown, ImagePlus, Trash2 } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import { createServerError } from '@/lib/server-error-message'

import { ticketRelations } from './ticket-draft'
import type { TicketPolicy } from './ticket-image-policy'
import type { Audience } from './ticket-session'
import {
  formatTicketFileSize,
  formatTicketNumber,
  TICKET_IMAGE_ACCEPT,
  TICKET_PRIORITIES,
  TICKET_TYPES,
  validateTicketImageBatch,
  type Ticket,
} from './ticket-types'
import type { TicketCreateDraft } from './use-ticket-create-draft'

export function TicketCreateDialog(props: {
  open: boolean
  onOpenChange: (open: boolean) => void
  userId?: number
  canViewTeam: boolean | undefined
  imagePolicy?: TicketPolicy
  pending: boolean
  error: string
  onClearError: () => void
  onError: (message: string) => void
  draft: TicketCreateDraft
  onJumpToTicket: (ticket: Ticket) => void
  onSubmit: (resolvedAudience: Audience) => Promise<void>
}) {
  const { t } = useTranslation()
  const draft = props.draft
  const [showRelatedSection, setShowRelatedSection] = useState(
    Boolean(draft.relatedKind || draft.related)
  )

  const body = draft.body.trim()
  const relatedRef = draft.related.trim()
  const bodyTooLong = [...body].length > 10_000
  const refTooLong = draft.refTooLong
  const isAccount = draft.type === 'account'
  const isRequest = draft.relatedKind === 'request'
  const canShare = props.canViewTeam && !isAccount
  const audience = draft.audience
  const accountConflict = draft.accountConflict
  const resolvedAudience =
    accountConflict ||
    draft.requestPending ||
    draft.requestFailed ||
    (audience === 'team' && (!props.canViewTeam || !draft.teamId))
      ? undefined
      : audience
  let refError = ''
  if (refTooLong) {
    refError = t('Business reference must be at most 64 UTF-8 bytes')
  } else if (accountConflict) {
    refError = t(
      'Account tickets cannot link to team requests. Remove the reference or change the issue type.'
    )
  } else if (audience === 'team' && props.canViewTeam === false) {
    refError = t('You are not in a team')
  } else if (audience === 'team' && props.canViewTeam && !draft.teamId) {
    refError = t(
      'Team ID unavailable. Refresh the ticket list before submitting.'
    )
  }

  let requestStatus = 'Not set'
  if (draft.requestPending) requestStatus = 'Loading...'
  if (draft.requestFailed) requestStatus = 'Failed to load data'

  const relatedTickets = useAuthQuery({
    queryKey: [
      'adty-tickets',
      props.userId,
      resolvedAudience,
      draft.teamId,
      'related',
      draft.relatedKind,
      relatedRef,
      draft.epoch,
    ],
    gcTime: 0,
    enabled:
      props.open &&
      !refTooLong &&
      Boolean(draft.relatedKind && relatedRef && resolvedAudience),
    retry: false,
    queryFn: async ({ signal }) => {
      const { data } = await api.get('/api/adty/tickets', {
        params: {
          scope: resolvedAudience,
          related_kind: draft.relatedKind,
          related_ref: relatedRef,
        },
        signal,
      })
      if (!data.success) {
        throw createServerError(data, t('Failed to load data'))
      }
      return (data.data?.tickets ?? []) as Ticket[]
    },
  })

  const relatedExpanded =
    showRelatedSection || Boolean(draft.relatedKind || draft.related)

  const awaitingScope =
    accountConflict || !audience || (audience === 'team' && !draft.teamId)
  const canSubmit =
    !props.pending &&
    draft.title.trim() !== '' &&
    body !== '' &&
    !bodyTooLong &&
    !(draft.relatedKind && (!relatedRef || refTooLong)) &&
    Boolean(resolvedAudience)

  let bodyHint = draft.complaint ? 'ticket-complaint-hint' : undefined
  if (bodyTooLong) bodyHint = 'ticket-body-error'
  const submitLabel = draft.complaint
    ? t('Submit complaint')
    : t('Create ticket')

  return (
    <Dialog
      open={props.open}
      onOpenChange={(nextOpen) => {
        if (!props.pending) props.onOpenChange(nextOpen)
      }}
      title={
        draft.complaint
          ? t('Report this site to the platform')
          : t('Create ticket')
      }
      description={
        draft.complaint
          ? t(
              'Only you and platform support can see this complaint. Site staff cannot see it.'
            )
          : t(
              'Describe your issue clearly. Images only — mask API keys, passwords, and payment details.'
            )
      }
      descriptionClassName={
        draft.complaint ? 'text-foreground font-medium' : undefined
      }
      contentClassName='sm:max-w-xl'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            className='rounded-full'
            disabled={props.pending}
            onClick={() => props.onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            variant='brand'
            className='rounded-full px-5'
            disabled={!canSubmit}
            onClick={() => {
              if (resolvedAudience) {
                void props.onSubmit(resolvedAudience)
              }
            }}
          >
            {props.pending ? t('Submitting...') : submitLabel}
          </Button>
        </>
      }
    >
      <div className='flex flex-col gap-3.5'>
        <div className='flex flex-col gap-1.5'>
          <Label htmlFor='ticket-title'>{t('Title')}</Label>
          <Input
            id='ticket-title'
            disabled={awaitingScope}
            maxLength={120}
            placeholder={t('Briefly summarize your issue')}
            value={draft.title}
            onChange={(event) => draft.update({ title: event.target.value })}
          />
        </div>

        <div className='grid gap-3 sm:grid-cols-2'>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor='ticket-type'>{t('Issue type')}</Label>
            <NativeSelect
              id='ticket-type'
              className='w-full'
              value={draft.type}
              disabled={draft.complaint}
              onChange={(event) => draft.changeType(event.target.value)}
            >
              {Object.entries(TICKET_TYPES)
                .filter(
                  ([value]) => (value === 'complaint') === draft.complaint
                )
                .map(([value, label]) => (
                  <NativeSelectOption value={value} key={value}>
                    {t(label)}
                  </NativeSelectOption>
                ))}
            </NativeSelect>
          </div>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor='ticket-priority'>{t('Priority')}</Label>
            <NativeSelect
              id='ticket-priority'
              disabled={awaitingScope}
              className='w-full'
              value={draft.priority}
              onChange={(event) =>
                draft.update({ priority: event.target.value })
              }
            >
              {Object.entries(TICKET_PRIORITIES).map(([value, label]) => (
                <NativeSelectOption value={value} key={value}>
                  {t(label)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>
        </div>

        {!draft.complaint &&
          (props.canViewTeam || isRequest || audience === 'team') && (
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor='ticket-audience'>{t('Ticket audience')}</Label>
              <NativeSelect
                id='ticket-audience'
                className='w-full'
                value={accountConflict ? 'personal' : (audience ?? '')}
                disabled={isAccount || Boolean(draft.relatedKind)}
                onChange={(event) => draft.changeAudience(event.target.value)}
              >
                {!audience && (
                  <NativeSelectOption value=''>
                    {t(requestStatus)}
                  </NativeSelectOption>
                )}
                <NativeSelectOption value='personal'>
                  {t('Only me and authorized support')}
                </NativeSelectOption>
                {!isAccount && (props.canViewTeam || audience === 'team') && (
                  <NativeSelectOption value='team'>
                    {t('My team and authorized support')}
                    {draft.teamId ? ` · ${t('Team ID')} ${draft.teamId}` : ''}
                  </NativeSelectOption>
                )}
              </NativeSelect>
              {!draft.relatedKind && refError && (
                <p role='alert' className='text-destructive text-xs'>
                  {refError}
                </p>
              )}
            </div>
          )}

        <div className='flex flex-col gap-1.5'>
          <Label htmlFor='ticket-body'>{t('Description')}</Label>
          {draft.complaint && (
            <p
              id='ticket-complaint-hint'
              className='text-muted-foreground text-sm'
            >
              {t(
                'Include any order number in the description. Track the response in My tickets.'
              )}
            </p>
          )}
          <Textarea
            id='ticket-body'
            disabled={awaitingScope}
            aria-invalid={bodyTooLong}
            aria-describedby={bodyHint}
            rows={4}
            placeholder={t(
              'Provide details, steps to reproduce, error messages, or request timestamps.'
            )}
            value={draft.body}
            onChange={(event) => draft.update({ body: event.target.value })}
          />
          {bodyTooLong && (
            <p id='ticket-body-error' className='text-destructive text-xs'>
              {t('Description must be at most 10000 characters')}
            </p>
          )}
        </div>

        {!draft.complaint && (
          <div className='border-border rounded-xl border'>
            <button
              type='button'
              className='hover:bg-muted/40 flex w-full items-center justify-between px-3.5 py-2.5 text-left text-xs font-medium transition-colors'
              aria-expanded={relatedExpanded}
              onClick={() => setShowRelatedSection((prev) => !prev)}
            >
              <span>
                {t('Related business reference (optional)')}
                {draft.relatedKind && draft.related.trim()
                  ? ` · ${draft.related.trim()}`
                  : ''}
              </span>
              <ChevronDown
                className={
                  relatedExpanded
                    ? 'size-4 rotate-180 transition-transform'
                    : 'size-4 transition-transform'
                }
                aria-hidden='true'
              />
            </button>
            {relatedExpanded && (
              <div className='border-border flex flex-col gap-2.5 border-t px-3.5 py-3'>
                <div className='grid gap-2.5 sm:grid-cols-2'>
                  <div className='flex flex-col gap-1'>
                    <Label htmlFor='ticket-related-kind' className='text-xs'>
                      {t('Related business')}
                    </Label>
                    <NativeSelect
                      id='ticket-related-kind'
                      className='w-full'
                      value={draft.relatedKind}
                      onChange={(event) => draft.changeKind(event.target.value)}
                    >
                      <NativeSelectOption value=''>
                        {t('None')}
                      </NativeSelectOption>
                      {Object.entries(ticketRelations)
                        .filter(
                          ([kind]) =>
                            !kind.startsWith('team_') ||
                            canShare ||
                            kind === draft.relatedKind
                        )
                        .map(([kind, label]) => (
                          <NativeSelectOption key={kind} value={kind}>
                            {t(label)}
                          </NativeSelectOption>
                        ))}
                    </NativeSelect>
                  </div>
                  {draft.relatedKind && (
                    <div className='flex flex-col gap-1'>
                      <Label htmlFor='ticket-related-ref' className='text-xs'>
                        {t('Business reference')}
                      </Label>
                      <Input
                        id='ticket-related-ref'
                        aria-invalid={Boolean(refError)}
                        aria-describedby={
                          refError ? 'ticket-ref-error' : undefined
                        }
                        aria-label={t('Business reference')}
                        value={draft.related}
                        onChange={(event) =>
                          draft.changeRelated(event.target.value)
                        }
                      />
                      {refError && (
                        <p
                          id='ticket-ref-error'
                          role='alert'
                          className='text-destructive text-xs'
                        >
                          {refError}
                        </p>
                      )}
                    </div>
                  )}
                </div>
                {Boolean(relatedTickets.data?.length) && (
                  <div className='bg-muted/40 flex flex-col items-start gap-1 rounded-lg p-2.5 text-xs'>
                    <p className='text-muted-foreground font-medium'>
                      {t('Open tickets for this reference')}
                    </p>
                    {relatedTickets.data?.map((ticket) => (
                      <Button
                        type='button'
                        variant='link'
                        size='sm'
                        className='h-auto p-0 text-xs'
                        key={ticket.id}
                        onClick={() => props.onJumpToTicket(ticket)}
                      >
                        {formatTicketNumber(ticket)} · {ticket.title}
                      </Button>
                    ))}
                  </div>
                )}
              </div>
            )}
          </div>
        )}
        <div className='border-border flex flex-col gap-2 rounded-xl border p-3.5'>
          <div className='flex flex-wrap items-center justify-between gap-2'>
            <Label
              htmlFor='ticket-create-images'
              className='flex items-center gap-1.5 text-xs font-medium'
            >
              <ImagePlus className='size-3.5' aria-hidden='true' />
              {t('Attachments (optional)')}
            </Label>
            {props.imagePolicy && (
              <span className='text-muted-foreground text-xs tabular-nums'>
                {t('Images used {{used}}/{{max}}', {
                  used: draft.createFiles.length,
                  max: props.imagePolicy.max_count,
                })}
              </span>
            )}
          </div>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Mask API keys, emails, verification codes and payment secrets before uploading. PNG, JPEG and WebP only.'
            )}
          </p>
          <Input
            id='ticket-create-images'
            type='file'
            multiple
            accept={TICKET_IMAGE_ACCEPT}
            disabled={props.pending || awaitingScope}
            onChange={(event) => {
              const picked = [...(event.target.files ?? [])]
              event.target.value = ''
              if (picked.length === 0) return
              const currentBytes = draft.createFiles.reduce(
                (sum, item) => sum + item.file.size,
                0
              )
              const validationError = validateTicketImageBatch(
                picked,
                draft.createFiles.length,
                currentBytes,
                props.imagePolicy,
                t
              )
              if (validationError) {
                props.onError(validationError)
                return
              }
              props.onClearError()
              draft.update({
                createFiles: [
                  ...draft.createFiles,
                  ...picked.map((file, index) => ({
                    id: `${Date.now()}-${index}-${Math.random().toString(36).slice(2)}`,
                    file,
                  })),
                ],
              })
            }}
          />
          {draft.createFiles.length > 0 && (
            <div className='border-border divide-border divide-y rounded-lg border'>
              {draft.createFiles.map((item) => (
                <div
                  key={item.id}
                  className='flex items-center justify-between gap-2 px-3 py-1.5 text-xs'
                >
                  <div className='min-w-0 flex-1'>
                    <p className='truncate font-medium'>{item.file.name}</p>
                    <p className='text-muted-foreground tabular-nums'>
                      {formatTicketFileSize(item.file.size)}
                    </p>
                  </div>
                  <Button
                    type='button'
                    size='icon-xs'
                    variant='ghost'
                    disabled={props.pending}
                    aria-label={t('Remove')}
                    onClick={() =>
                      draft.update({
                        createFiles: draft.createFiles.filter(
                          (entry) => entry.id !== item.id
                        ),
                      })
                    }
                  >
                    <Trash2 className='size-3.5' aria-hidden='true' />
                  </Button>
                </div>
              ))}
            </div>
          )}
        </div>

        {props.error && (
          <p role='alert' className='text-destructive text-sm'>
            {props.error}
          </p>
        )}
      </div>
    </Dialog>
  )
}
