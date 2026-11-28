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
import type { Table } from '@tanstack/react-table'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Combobox } from '@/components/ui/combobox'

import { CompactDateTimeRangePicker } from '../../components/compact-date-time-range-picker'
import {
  LogsFilterField,
  LogsFilterInput,
  LogsFilterToolbar,
} from '../../components/logs-filter-toolbar'
import type { AuditFilters, AuditLog } from '../api'

const TEXT_FILTER_DEBOUNCE_MS = 350

function AuditFilterSelect(props: {
  label: string
  value: string
  options: { value: string; label: string; disabled?: boolean }[]
  onChange: (value: string) => void
}) {
  return (
    <LogsFilterField>
      <Combobox
        options={props.options}
        value={props.value}
        onValueChange={(value) => {
          if (value !== null) props.onChange(value)
        }}
        aria-label={props.label}
        className='w-full'
      />
    </LogsFilterField>
  )
}

export function AuditLogFilterBar(props: {
  table: Table<AuditLog>
  filters: AuditFilters
  onChange: (patch: Partial<AuditFilters>) => void
  scope: 'all' | 'self'
  accessOnly?: boolean
  tokenScope: string
  defaultTokenScope: string
  currentTokenRef?: string
  onTokenScopeChange: (value: string) => void
  isFetching: boolean
  onSearch: () => void
  onReset: () => void
}) {
  const { t } = useTranslation()
  const [tokenRefDraft, setTokenRefDraft] = useState(
    props.filters.token_ref ?? ''
  )
  const [requestIdDraft, setRequestIdDraft] = useState(
    props.filters.request_id ?? ''
  )
  const [usernameDraft, setUsernameDraft] = useState(
    props.filters.username ?? ''
  )
  const onChangeRef = useRef(props.onChange)
  onChangeRef.current = props.onChange
  const filtersRef = useRef(props.filters)
  filtersRef.current = props.filters

  // Sync local drafts when parent resets or updates filters externally.
  useEffect(() => {
    setTokenRefDraft(props.filters.token_ref ?? '')
  }, [props.filters.token_ref])

  useEffect(() => {
    setRequestIdDraft(props.filters.request_id ?? '')
  }, [props.filters.request_id])

  useEffect(() => {
    setUsernameDraft(props.filters.username ?? '')
  }, [props.filters.username])

  // Debounce text filter updates so typing does not fire a query per keystroke.
  useEffect(() => {
    const nextTokenRef = tokenRefDraft || undefined
    const nextRequestId = requestIdDraft || undefined
    const nextUsername = usernameDraft || undefined
    const current = filtersRef.current
    if (
      nextTokenRef === current.token_ref &&
      nextRequestId === current.request_id &&
      nextUsername === current.username
    ) {
      return
    }
    const timer = window.setTimeout(() => {
      onChangeRef.current({
        token_ref: nextTokenRef,
        request_id: nextRequestId,
        username: nextUsername,
      })
    }, TEXT_FILTER_DEBOUNCE_MS)
    return () => window.clearTimeout(timer)
  }, [tokenRefDraft, requestIdDraft, usernameDraft])

  const handleSearch = () => {
    const nextTokenRef = tokenRefDraft || undefined
    const nextRequestId = requestIdDraft || undefined
    const nextUsername = usernameDraft || undefined
    const current = filtersRef.current
    if (
      nextTokenRef !== current.token_ref ||
      nextRequestId !== current.request_id ||
      nextUsername !== current.username
    ) {
      props.onChange({
        token_ref: nextTokenRef,
        request_id: nextRequestId,
        username: nextUsername,
      })
      return
    }
    props.onSearch()
  }

  const handleReset = () => {
    setTokenRefDraft('')
    setRequestIdDraft('')
    setUsernameDraft('')
    props.onReset()
  }

  const dateFilter = (
    <LogsFilterField wide>
      <CompactDateTimeRangePicker
        start={
          props.filters.start_timestamp === undefined
            ? undefined
            : new Date(props.filters.start_timestamp * 1000)
        }
        end={
          props.filters.end_timestamp === undefined
            ? undefined
            : new Date(props.filters.end_timestamp * 1000)
        }
        onChange={({ start, end }) =>
          props.onChange({
            start_timestamp: start
              ? Math.floor(start.getTime() / 1000)
              : undefined,
            end_timestamp: end ? Math.floor(end.getTime() / 1000) : undefined,
          })
        }
      />
    </LogsFilterField>
  )
  const mainFilters = (
    <>
      <AuditFilterSelect
        label={t('Result')}
        value={props.filters.success ?? 'all'}
        options={[
          { value: 'all', label: t('All results') },
          { value: 'true', label: t('Success') },
          { value: 'false', label: t('Failed') },
        ]}
        onChange={(value) =>
          props.onChange({ success: value === 'all' ? undefined : value })
        }
      />
      {props.accessOnly ? (
        <AuditFilterSelect
          label={t('Token scope')}
          value={props.tokenScope}
          options={[
            { value: 'all', label: t('All tokens') },
            {
              value: 'current',
              label: t('Current token'),
              disabled: !props.currentTokenRef,
            },
            {
              value: 'historical',
              label: t('Historical tokens'),
              disabled: props.currentTokenRef === undefined,
            },
          ]}
          onChange={props.onTokenScopeChange}
        />
      ) : (
        <AuditFilterSelect
          label={t('Category')}
          value={props.filters.category ?? 'all'}
          options={[
            { value: 'all', label: t('All categories') },
            { value: 'login', label: t('Login') },
            { value: 'security', label: t('Account security') },
            { value: 'operation', label: t('Operation audit') },
            { value: 'access_token', label: t('Access Token') },
          ]}
          onChange={(value) =>
            props.onChange({ category: value === 'all' ? undefined : value })
          }
        />
      )}
    </>
  )
  const advancedFilters =
    !props.accessOnly || props.scope === 'all' ? (
      <>
        {!props.accessOnly && (
          <>
            <LogsFilterField>
              <LogsFilterInput
                aria-label={t('Token identifier')}
                placeholder={t('Token identifier')}
                value={tokenRefDraft}
                onChange={(event) => setTokenRefDraft(event.target.value)}
              />
            </LogsFilterField>
            <LogsFilterField>
              <LogsFilterInput
                aria-label={t('Request ID')}
                placeholder={t('Request ID')}
                value={requestIdDraft}
                onChange={(event) => setRequestIdDraft(event.target.value)}
              />
            </LogsFilterField>
          </>
        )}
        {props.scope === 'all' && (
          <LogsFilterField>
            <LogsFilterInput
              aria-label={t('Username')}
              placeholder={t('Username')}
              value={usernameDraft}
              onChange={(event) => setUsernameDraft(event.target.value)}
            />
          </LogsFilterField>
        )}
      </>
    ) : undefined
  const advancedCount = [
    tokenRefDraft,
    requestIdDraft,
    usernameDraft,
  ].filter(Boolean).length
  const filterCount =
    advancedCount +
    [
      props.filters.success,
      props.filters.category,
      props.tokenScope !== props.defaultTokenScope,
    ].filter(Boolean).length
  const hasFilters =
    filterCount > 0 ||
    props.filters.start_timestamp !== undefined ||
    props.filters.end_timestamp !== undefined
  return (
    <LogsFilterToolbar
      table={props.table}
      primaryFilters={
        <>
          {dateFilter}
          {mainFilters}
        </>
      }
      advancedFilters={advancedFilters}
      mobilePinnedFilters={dateFilter}
      mobileFilters={
        <>
          {mainFilters}
          {advancedFilters}
        </>
      }
      mobileFilterCount={filterCount}
      advancedFilterCount={advancedCount}
      hasActiveFilters={hasFilters}
      hasAdvancedActiveFilters={advancedCount > 0}
      searchLoading={props.isFetching}
      onSearch={handleSearch}
      onReset={handleReset}
    />
  )
}
