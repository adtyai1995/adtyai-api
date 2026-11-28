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
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { formatUserIdentity } from '@/lib/format-user-identity'

import { TicketPriorityPill, TicketStatusPill } from './ticket-badges'
import {
  formatTicketNumber,
  formatTicketShortTime,
  TICKET_TYPES,
  type Ticket,
} from './ticket-types'

export function TicketListPanel(props: {
  tickets: Ticket[]
  total: number
  page: number
  totalPages: number
  isAdminView: boolean
  isPending: boolean
  isError: boolean
  isFetching: boolean
  pending: boolean
  error: string
  onRetry: () => void
  onSelectTicket: (id: number) => void
  onPrevPage: () => void
  onNextPage: () => void
}) {
  const { t } = useTranslation()

  return (
    <>
      {props.error && (
        <div className='border-border border-b px-5 py-2.5'>
          <p role='alert' className='text-destructive text-sm'>
            {props.error}
          </p>
        </div>
      )}

      {props.isPending && (
        <div className='p-8'>
          <LoadingState />
        </div>
      )}

      {props.isError && (
        <div className='p-8'>
          <ErrorState onRetry={props.onRetry} />
        </div>
      )}

      {!props.isPending && !props.isError && props.tickets.length === 0 && (
        <div className='py-12'>
          <EmptyState title={t('No tickets')} />
        </div>
      )}

      {!props.isPending && !props.isError && props.tickets.length > 0 && (
        <div className='divide-border divide-y'>
          {props.tickets.map((ticket) => {
            const timestampText = formatTicketShortTime(ticket.created_at)
            const submitterText =
              ticket.user_id > 0 || ticket.username
                ? formatUserIdentity(ticket.user_id, ticket.username)
                : ''
            const assigneeText = ticket.assignee_id
              ? formatUserIdentity(ticket.assignee_id, ticket.assignee_username)
              : ''

            return (
              <button
                key={ticket.id}
                type='button'
                className='hover:bg-muted/35 focus-visible:ring-ring flex w-full items-center justify-between gap-4 px-5 py-4 text-left transition-colors focus-visible:ring-2 focus-visible:outline-none focus-visible:ring-inset'
                disabled={props.pending}
                onClick={() => props.onSelectTicket(ticket.id)}
              >
                <div className='flex min-w-0 flex-1 flex-col gap-1.5'>
                  <p className='text-foreground truncate text-[15px] font-medium'>
                    {ticket.title}
                  </p>
                  <p className='text-muted-foreground truncate text-xs'>
                    <span className='font-mono'>
                      {formatTicketNumber(ticket)}
                    </span>
                    {' · '}
                    {t(TICKET_TYPES[ticket.type] ?? 'Other')}
                  </p>
                  <div className='text-muted-foreground flex flex-wrap items-center gap-2 text-xs'>
                    <TicketPriorityPill priority={ticket.priority} />
                    {timestampText && (
                      <span className='tabular-nums'>{timestampText}</span>
                    )}
                    {props.isAdminView && submitterText && (
                      <span>{submitterText}</span>
                    )}
                    {props.isAdminView && assigneeText && (
                      <span className='bg-muted rounded-full px-2 py-0.5 text-[11px]'>
                        {t('Ticket assignee')}: {assigneeText}
                      </span>
                    )}
                    {!props.isAdminView && ticket.team_shared && (
                      <span className='bg-muted rounded-full px-2 py-0.5 text-[11px]'>
                        {t('Team tickets')}
                      </span>
                    )}
                  </div>
                </div>

                <div className='shrink-0'>
                  <TicketStatusPill
                    status={ticket.status}
                    assigneeId={ticket.assignee_id}
                  />
                </div>
              </button>
            )
          })}
        </div>
      )}

      {!props.isError && (
        <div className='border-border flex flex-wrap items-center justify-between gap-3 border-t px-5 py-3'>
          <p className='text-muted-foreground text-xs tabular-nums'>
            {t('Page {{page}} of {{totalPages}}, {{total}} tickets total', {
              page: props.page,
              totalPages: props.totalPages,
              total: props.total,
            })}
          </p>
          <div className='flex items-center gap-2'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.page <= 1 || props.isFetching}
              onClick={props.onPrevPage}
            >
              {t('Previous page')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant='outline'
              disabled={props.page >= props.totalPages || props.isFetching}
              onClick={props.onNextPage}
            >
              {t('Next page')}
            </Button>
          </div>
        </div>
      )}
    </>
  )
}
