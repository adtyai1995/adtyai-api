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
  Download,
  LifeBuoy,
  Plus,
  RefreshCw,
  SlidersHorizontal,
  X,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { ChatAction } from '@/lib/chat/chat-action'
import { cn } from '@/lib/utils'

import {
  TICKET_PRIORITIES,
  TICKET_STATUS_FILTER_OPTIONS,
  TICKET_TYPES,
  type TicketScope,
} from './ticket-types'

const SELECT_PILL_CLASS =
  'w-auto min-w-[104px] [&_select]:h-9 [&_select]:rounded-full [&_select]:px-3.5 [&_select]:pr-8 [&_select]:text-sm'

export function TicketListToolbar(props: {
  isAdminView: boolean
  scope: TicketScope
  canViewTeam: boolean
  canManage: boolean
  allowComplaint: boolean
  showPolicyButton: boolean
  pending: boolean
  isFetching: boolean
  searchInput: string
  statusFilter: string
  priorityFilter: string
  typeFilter: string
  assigneeInput: string
  dateFrom: string
  dateTo: string
  hasActiveFilters: boolean
  onScopeChange: (scope: 'personal' | 'team') => void
  onOpenCreate: () => void
  onOpenComplaint: () => void
  onOpenPolicy: () => void
  onExport: () => void
  onRefresh: () => void
  onSearchInputChange: (value: string) => void
  onStatusFilterChange: (value: string) => void
  onPriorityFilterChange: (value: string) => void
  onTypeFilterChange: (value: string) => void
  onAssigneeInputChange: (value: string) => void
  onDateFromChange: (value: string) => void
  onDateToChange: (value: string) => void
  onClearFilters: () => void
}) {
  const { t } = useTranslation()

  return (
    <div className='border-border flex flex-col gap-3.5 border-b px-5 py-4'>
      <div className='flex flex-wrap items-center justify-between gap-3'>
        <div className='flex flex-wrap items-center gap-3'>
          <div className='flex items-center gap-2'>
            <LifeBuoy
              className='text-foreground size-4.5 shrink-0'
              aria-hidden='true'
            />
            <h2 className='text-foreground text-[15px] font-semibold'>
              {t('Ticket list')}
            </h2>
          </div>
          {!props.isAdminView &&
            (props.canViewTeam || props.scope === 'team') && (
              <div className='bg-muted inline-flex items-center rounded-full p-0.5'>
                {(['personal', 'team'] as const).map((value) => (
                  <Button
                    key={value}
                    type='button'
                    size='sm'
                    variant='ghost'
                    aria-pressed={props.scope === value}
                    className={cn(
                      'rounded-full px-3 py-1 text-xs font-medium transition-colors',
                      props.scope === value
                        ? 'bg-background text-foreground shadow-xs'
                        : 'text-muted-foreground hover:text-foreground'
                    )}
                    onClick={() => props.onScopeChange(value)}
                  >
                    {value === 'personal' ? t('My tickets') : t('Team tickets')}
                  </Button>
                ))}
              </div>
            )}
        </div>

        <div className='flex flex-wrap items-center gap-2'>
          {!props.isAdminView && <ChatAction />}
          {!props.isAdminView && props.allowComplaint && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-8 rounded-full px-3.5'
              onClick={props.onOpenComplaint}
            >
              {t('Report this site to the platform')}
            </Button>
          )}
          {!props.isAdminView && (
            <Button
              type='button'
              variant='brand'
              size='sm'
              className='h-8 rounded-full px-4 shadow-none'
              onClick={props.onOpenCreate}
            >
              <Plus className='size-3.5' aria-hidden='true' />
              {t('Create ticket')}
            </Button>
          )}
          {props.showPolicyButton && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-8 rounded-full px-3.5'
              onClick={props.onOpenPolicy}
            >
              <SlidersHorizontal className='size-3.5' aria-hidden='true' />
              {t('Ticket image limits')}
            </Button>
          )}
          {props.isAdminView && props.canManage && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='h-8 rounded-full px-3.5'
              disabled={props.pending}
              onClick={props.onExport}
            >
              <Download className='size-3.5' aria-hidden='true' />
              {t('Export')}
            </Button>
          )}
          <Button
            type='button'
            variant='outline'
            size='sm'
            className='h-8 rounded-full px-3.5'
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

      {props.isAdminView && (
        <div className='flex flex-wrap items-center gap-2'>
          <Input
            aria-label={t('Search ticket no., title, username')}
            placeholder={t('Search ticket no., title, username')}
            className='h-9 min-w-[200px] flex-1 rounded-full px-4'
            value={props.searchInput}
            onChange={(event) => props.onSearchInputChange(event.target.value)}
          />
          <NativeSelect
            aria-label={t('Status')}
            className={SELECT_PILL_CLASS}
            value={props.statusFilter}
            onChange={(event) => props.onStatusFilterChange(event.target.value)}
          >
            <NativeSelectOption value=''>
              {t('All statuses')}
            </NativeSelectOption>
            {TICKET_STATUS_FILTER_OPTIONS.map((option) => (
              <NativeSelectOption key={option.value} value={option.value}>
                {t(option.labelKey)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <NativeSelect
            aria-label={t('Priority')}
            className={SELECT_PILL_CLASS}
            value={props.priorityFilter}
            onChange={(event) =>
              props.onPriorityFilterChange(event.target.value)
            }
          >
            <NativeSelectOption value=''>
              {t('All priorities')}
            </NativeSelectOption>
            {Object.entries(TICKET_PRIORITIES).map(([value, label]) => (
              <NativeSelectOption key={value} value={value}>
                {t(label)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
          <NativeSelect
            aria-label={t('Type')}
            className={SELECT_PILL_CLASS}
            value={props.typeFilter}
            onChange={(event) => props.onTypeFilterChange(event.target.value)}
          >
            <NativeSelectOption value=''>{t('All types')}</NativeSelectOption>
            {Object.entries(TICKET_TYPES)
              .filter(
                ([value]) => value !== 'complaint' || props.scope === 'platform'
              )
              .map(([value, label]) => (
                <NativeSelectOption key={value} value={value}>
                  {t(label)}
                </NativeSelectOption>
              ))}
          </NativeSelect>
          <Input
            aria-label={t('Assignee ID')}
            placeholder={t('Assignee ID')}
            inputMode='numeric'
            className='h-9 w-28 rounded-full px-3.5 sm:w-32'
            value={props.assigneeInput}
            onChange={(event) =>
              props.onAssigneeInputChange(
                event.target.value.replaceAll(/\D+/g, '')
              )
            }
          />
          <Input
            type='date'
            aria-label={t('Start date')}
            className='h-9 w-36 rounded-full px-3.5'
            value={props.dateFrom}
            onChange={(event) => props.onDateFromChange(event.target.value)}
          />
          <Input
            type='date'
            aria-label={t('End date')}
            className='h-9 w-36 rounded-full px-3.5'
            value={props.dateTo}
            onChange={(event) => props.onDateToChange(event.target.value)}
          />
          {props.hasActiveFilters && (
            <Button
              type='button'
              variant='ghost'
              size='sm'
              className='text-muted-foreground h-9 rounded-full px-3'
              onClick={props.onClearFilters}
            >
              <X className='size-3.5' aria-hidden='true' />
              {t('Reset')}
            </Button>
          )}
        </div>
      )}
    </div>
  )
}
