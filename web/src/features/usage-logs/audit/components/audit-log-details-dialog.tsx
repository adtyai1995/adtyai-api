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
import { useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { Dialog } from '@/components/dialog'
import { StatusBadge } from '@/components/status-badge'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { getAccessTokenScopes } from '@/lib/access-token-scopes-api'
import { mentionsRefund } from '@/lib/finance-display'
import { formatTimestampToDate } from '@/lib/format'

import {
  DetailRow,
  DetailSection,
} from '../../components/dialogs/log-detail-layout'
import type { AuditLog } from '../api'
import {
  auditFieldLabel,
  buildAuditDetails,
  formatAuditObject,
} from '../lib/audit-details'
import { AuditDetailFields } from './audit-detail-fields'
import { AuditDetailValue } from './audit-detail-value'

export function AuditLogDetailsDialog(props: {
  entry: AuditLog | null
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const entry = props.entry
  const isOpen = props.open && entry !== null
  const scopes = useAuthQuery({
    queryKey: ['access-token-scopes'],
    queryFn: getAccessTokenScopes,
    enabled:
      isOpen &&
      (entry.action === 'access_token.generate' ||
        entry.action === 'access_token.update'),
    staleTime: Infinity,
  })
  const detail = useMemo(
    () =>
      isOpen
        ? buildAuditDetails(entry, t, {
            scopeResources: scopes.data?.resources,
          })
        : null,
    [isOpen, entry, t, scopes.data?.resources]
  )

  if (!entry || !detail) {
    return null
  }

  const identifiers = [
    {
      label: t('Route'),
      value: mentionsRefund(entry.route) ? '' : entry.route,
    },
    { label: t('Request ID'), value: entry.request_id },
    { label: t('Token identifier'), value: entry.token_ref },
  ].filter((field) => !!field.value)
  const officialFields = [
    {
      label: t('Site ID'),
      value:
        entry.site_id === null || entry.site_id === undefined
          ? ''
          : String(entry.site_id),
      copyable: true,
    },
    {
      label: t('Object'),
      value: formatAuditObject(entry),
    },
    { label: t('Before value'), value: entry.before_value, copyable: true },
    { label: t('After value'), value: entry.after_value, copyable: true },
    { label: t('Reason'), value: entry.reason },
    { label: t('Approval association'), value: entry.approval_ref },
  ].filter(
    (field) =>
      field.value !== undefined &&
      field.value !== null &&
      field.value !== '' &&
      !mentionsRefund(String(field.value))
  )
  const hasOperation =
    detail.actor ||
    detail.target ||
    detail.authentication ||
    detail.fields.length ||
    officialFields.length ||
    detail.metadataUnavailable
  const hasRequest = Boolean(
    entry.method ||
    entry.status ||
    entry.ip ||
    entry.user_agent ||
    identifiers.length
  )

  return (
    <Dialog
      open={props.open}
      onOpenChange={props.onOpenChange}
      title={t('Log Details')}
      description={t('View the complete details for this log entry')}
      descriptionClassName='sr-only'
      contentClassName='min-w-0 sm:max-w-lg max-sm:max-h-(--dialog-available-height) max-sm:w-[calc(100vw-1.5rem)] max-sm:max-w-[calc(100vw-1.5rem)]'
      titleClassName='text-base'
      contentHeight='auto'
      bodyClassName='space-y-3'
    >
      <div className='min-w-0 space-y-1.5'>
        <p className='text-sm leading-relaxed font-medium break-words'>
          {detail.summary}
        </p>
        {detail.operation?.description && (
          <p className='text-muted-foreground text-sm leading-relaxed break-words'>
            {detail.operation.description}
          </p>
        )}
        <div className='flex flex-wrap items-center gap-2 text-xs'>
          <StatusBadge
            label={entry.success ? t('Success') : t('Failed')}
            variant={entry.success ? 'success' : 'danger'}
            copyable={false}
          />
          {Number.isFinite(entry.created_at) && (
            <span className='text-muted-foreground tabular-nums'>
              {formatTimestampToDate(entry.created_at, 'seconds')}
            </span>
          )}
        </div>
      </div>
      {detail.operation && (
        <DetailSection
          label={
            detail.quotaOperation
              ? t('Quota adjustment details')
              : t('Token operation details')
          }
        >
          <AuditDetailFields fields={detail.operation.fields} />
        </DetailSection>
      )}
      {hasOperation && (
        <DetailSection label={t('Operation Audit Info')}>
          {detail.actor && (
            <DetailRow label={t('Operator')} value={detail.actor} />
          )}
          {detail.actorRole && (
            <DetailRow label={t('Role')} value={detail.actorRole} />
          )}
          {!detail.operation && detail.target && (
            <DetailRow label={t('Target')} value={detail.target} />
          )}
          {detail.authentication && (
            <DetailRow
              label={t('Authentication Method')}
              value={detail.authentication}
            />
          )}
          {officialFields.length > 0 && (
            <AuditDetailFields fields={officialFields} />
          )}
          {!detail.operation && <AuditDetailFields fields={detail.fields} />}
          {detail.metadataUnavailable && (
            <p className='text-muted-foreground text-xs'>
              {t('Audit metadata is unavailable')}
            </p>
          )}
        </DetailSection>
      )}
      {hasRequest && (
        <DetailSection label={t('Request')}>
          {entry.method && (
            <DetailRow label={t('Method')} value={entry.method} mono />
          )}
          {!!entry.status && (
            <DetailRow label='HTTP' value={entry.status} mono />
          )}
          {entry.ip && <DetailRow label='IP' value={entry.ip} mono />}
          {entry.user_agent && (
            <DetailRow
              label={t('Client')}
              value={
                <AuditDetailValue
                  label={t('User Agent')}
                  value={entry.user_agent}
                  mono
                  copyable
                />
              }
            />
          )}
          {identifiers.map((field) => (
            <DetailRow
              key={field.label}
              label={field.label}
              value={
                <AuditDetailValue
                  label={field.label}
                  value={field.value}
                  mono
                  copyable
                />
              }
            />
          ))}
        </DetailSection>
      )}
      {!!Object.keys(detail.extra).length && (
        <DetailSection label={t('Additional information')}>
          <AuditDetailFields
            fields={Object.entries(detail.extra).map(([key, value]) => ({
              label: auditFieldLabel(key, t),
              value,
            }))}
          />
        </DetailSection>
      )}
    </Dialog>
  )
}
