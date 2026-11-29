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
  AlertTriangle,
  Check,
  Copy,
  Headphones,
  Info,
  LogIn,
  Route,
  Settings2,
  ShieldCheck,
  UserCog,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { PolicyDecisionRecord } from '@/features/system-settings/request-policies/decision-record'
import { formatLogQuota, formatTokens } from '@/lib/format'
import { translateServerText } from '@/lib/server-error-message'

import { AuditDetailFields } from '../../../audit/components/audit-detail-fields'
import type { UsageLog } from '../../../data/schema'
import {
  getParamOverrideActionLabel,
  parseAuditLine,
} from '../../../lib/format'
import { buildQuotaAuditOperation } from '../../../lib/quota-audit-operation'
import type { LogOtherData } from '../../../types'
import { PluginAuthorLink } from '../../plugin-author-link'
import { DetailRow, DetailSection } from '../log-detail-layout'

const CHANNEL_FIELD_LABELS: Record<string, string> = {
  status: 'Status',
  models: 'Models',
  group: 'Group',
  type: 'Type',
  base_url: 'Base URL',
  key: 'Key',
}

function quotaSaturationKindLabel(
  kind: 'overflow' | 'underflow' | 'nan',
  t: (key: string) => string
): string {
  if (kind === 'overflow') return t('Overflow')
  if (kind === 'underflow') return t('Underflow')
  return t('Invalid (NaN)')
}

export function RequestConversionSection(props: {
  other: LogOtherData | null
  logType: number
  isAdmin: boolean
  copiedText: string | null
  onCopy: (text: string) => void
}) {
  const { t } = useTranslation()
  const { other, logType, isAdmin, copiedText, onCopy } = props
  const conversionChain =
    other && Array.isArray(other.request_conversion)
      ? other.request_conversion.filter(Boolean)
      : []
  const showConversion =
    isAdmin &&
    logType !== 6 &&
    (other?.request_path || conversionChain.length > 0)

  if (!showConversion) return null

  const conversionLabel =
    conversionChain.length <= 1
      ? t('Native format')
      : conversionChain.join(' -> ')

  return (
    <DetailSection label={t('Request Conversion')}>
      <div className='relative min-w-0'>
        <Button
          variant='ghost'
          size='sm'
          className='absolute top-0 right-0 h-5 w-5 p-0'
          onClick={() => onCopy(conversionLabel)}
          title={t('Copy to clipboard')}
          aria-label={t('Copy to clipboard')}
        >
          {copiedText === conversionLabel ? (
            <Check className='text-success size-3' />
          ) : (
            <Copy className='size-3' />
          )}
        </Button>
        <div className='min-w-0 space-y-1 pr-6'>
          {other?.request_path && (
            <DetailRow label={t('Path')} value={other.request_path} mono />
          )}
          <div className='flex min-w-0 items-center gap-1.5 text-xs'>
            <Route
              className='text-muted-foreground size-3'
              aria-hidden='true'
            />
            <span className='min-w-0 break-all sm:wrap-break-word'>
              {conversionLabel}
            </span>
          </div>
        </div>
      </div>
    </DetailSection>
  )
}

export function AdminDiagnosticsSections(props: {
  log: UsageLog
  other: LogOtherData | null
  isAdmin: boolean
  isRoot: boolean
  isViolation: boolean
  isRefund: boolean
}) {
  const { t } = useTranslation()
  const { log, other, isAdmin, isRoot, isViolation, isRefund } = props
  const adminInfo = other?.admin_info

  return (
    <>
      {isAdmin && adminInfo?.request_policy?.length ? (
        <DetailSection
          label={t('Request policy decisions')}
          icon={<Route className='size-4' />}
        >
          <PolicyDecisionRecord events={adminInfo.request_policy} />
        </DetailSection>
      ) : null}

      {isAdmin && adminInfo?.quota_saturation && (
        <DetailSection
          icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
          label={t('Quota clamped')}
          variant='danger'
        >
          <p className='mb-1 text-xs wrap-break-word'>
            {t('Quota saturation protection triggered')}
          </p>
          <DetailRow
            label={t('Kind')}
            value={quotaSaturationKindLabel(adminInfo.quota_saturation.kind, t)}
          />
          <DetailRow
            label={t('Original value')}
            value={String(adminInfo.quota_saturation.original)}
            mono
          />
          <DetailRow
            label={t('Clamped to')}
            value={String(adminInfo.quota_saturation.clamped)}
            mono
          />
          <DetailRow
            label={t('Operation')}
            value={adminInfo.quota_saturation.op}
            mono
          />
        </DetailSection>
      )}

      {isAdmin && adminInfo?.reject_reason && (
        <DetailSection
          icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
          label={t('Reject Reason')}
          variant='danger'
        >
          <p className='text-xs wrap-break-word'>{adminInfo.reject_reason}</p>
        </DetailSection>
      )}

      {isViolation && other && (
        <DetailSection
          icon={<AlertTriangle className='size-3.5' aria-hidden='true' />}
          label={t('Violation Fee')}
          variant='danger'
        >
          {other.violation_fee_code && (
            <DetailRow
              label={t('Violation Code')}
              value={other.violation_fee_code}
              mono
            />
          )}
          {other.violation_fee_marker && (
            <DetailRow
              label={t('Violation Marker')}
              value={other.violation_fee_marker}
            />
          )}
          <DetailRow
            label={t('Fee Amount')}
            value={formatLogQuota(other.fee_quota ?? log.quota)}
            mono
          />
        </DetailSection>
      )}

      {isRefund && other && (other.task_id || other.reason) && (
        <DetailSection label={t('Refund Details')}>
          {other.task_id && (
            <DetailRow label={t('Task ID')} value={other.task_id} mono />
          )}
          {other.reason && (
            <DetailRow
              label={t('Reason')}
              value={translateServerText(t, other.reason)}
            />
          )}
        </DetailSection>
      )}

      {isAdmin && adminInfo?.task_plugin ? (
        <DetailSection label={t('Task Plugin')}>
          <DetailRow
            label={t('Plugin key')}
            value={adminInfo.task_plugin.key}
            mono
          />
          <DetailRow label={t('Name')} value={adminInfo.task_plugin.name} />
          {adminInfo.task_plugin.version ? (
            <DetailRow
              label={t('Version')}
              value={adminInfo.task_plugin.version}
              mono
            />
          ) : null}
          {adminInfo.task_plugin.author ? (
            <DetailRow
              label={t('Plugin author')}
              value={
                <PluginAuthorLink author={adminInfo.task_plugin.author} showUrl />
              }
            />
          ) : null}
        </DetailSection>
      ) : null}

      {isRoot && other?.root_info ? (
        <DetailSection label={t('Root Diagnostics')}>
          {other.root_info.task_plugin ? (
            <>
              <DetailRow
                label={t('API Version')}
                value={String(other.root_info.task_plugin.api_version)}
                mono
              />
              <DetailRow
                label={t('Plugin Generation')}
                value={String(other.root_info.task_plugin.generation)}
                mono
              />
            </>
          ) : null}
          {other.root_info.upstream_task_id ? (
            <DetailRow
              label={t('Upstream Task ID')}
              value={other.root_info.upstream_task_id}
              mono
            />
          ) : null}
          {other.root_info.node_name ? (
            <DetailRow
              label={t('Node Name')}
              value={other.root_info.node_name}
              mono
            />
          ) : null}
        </DetailSection>
      ) : null}
    </>
  )
}

export function AuditAndLoginSections(props: {
  log: UsageLog
  other: LogOtherData | null
  isAdmin: boolean
  operationText: string | null
}) {
  const { t } = useTranslation()
  const { log, other, isAdmin, operationText } = props
  const isTopup = log.type === 1
  const isManage = log.type === 3
  const isLogin = log.type === 7
  const adminInfo = other?.admin_info

  const topupAuditFields =
    isTopup && isAdmin && adminInfo
      ? ([
          adminInfo.payment_method && {
            label: t('Order Payment Method'),
            value: adminInfo.payment_method,
          },
          adminInfo.callback_payment_method && {
            label: t('Callback Payment Method'),
            value: adminInfo.callback_payment_method,
          },
          adminInfo.caller_ip && {
            label: t('Callback Caller IP'),
            value: adminInfo.caller_ip,
          },
          adminInfo.server_ip && {
            label: t('Server IP'),
            value: adminInfo.server_ip,
          },
          adminInfo.node_name && {
            label: t('Node Name'),
            value: adminInfo.node_name,
          },
          adminInfo.version && {
            label: t('System Version'),
            value: adminInfo.version,
          },
        ].filter(Boolean) as Array<{ label: string; value: string }>)
      : []

  const showLegacyTopupWarning = isTopup && isAdmin && !adminInfo
  const showTopupAuditSection =
    isTopup && isAdmin && (topupAuditFields.length > 0 || showLegacyTopupWarning)

  const manageOperator = (() => {
    if (!isManage || !isAdmin || !adminInfo) return null
    const username = adminInfo.admin_username
    const id = adminInfo.admin_id
    const hasUsername = username != null && String(username).trim() !== ''
    const hasId = id != null && String(id).trim() !== ''
    if (!hasUsername && !hasId) return null
    if (hasUsername && hasId) return `${username} (ID: ${id})`
    if (hasUsername) return String(username)
    return `ID: ${id}`
  })()

  const authMethodLabel = (() => {
    if (!isManage || !isAdmin || !adminInfo?.auth_method) return ''
    if (adminInfo.auth_method === 'access_token') return t('Access Token')
    if (adminInfo.auth_method === 'session') return t('Session')
    return String(adminInfo.auth_method)
  })()

  const quotaOperation = isTopup
    ? buildQuotaAuditOperation(
        other?.op?.action ?? '',
        other?.op?.params ?? {},
        true,
        t
      )
    : null

  const auditRoute = isManage && isAdmin ? other?.audit_info : undefined
  const changedFieldTokens =
    isManage && isAdmin && Array.isArray(other?.op?.params?.changed_fields)
      ? (other.op.params.changed_fields as string[])
      : []
  const changedFieldsText = changedFieldTokens
    .map((field) => t(CHANNEL_FIELD_LABELS[field] ?? field))
    .join(', ')
  const showManageAuditSection =
    isManage && isAdmin && (operationText != null || auditRoute != null)

  const loginAuditFields = isLogin
    ? ([
        other?.login_method && {
          label: t('Login Method'),
          value: String(other.login_method),
        },
        log.ip && {
          label: t('IP Address'),
          value: log.ip,
        },
        other?.user_agent && {
          label: t('User Agent'),
          value: String(other.user_agent),
        },
      ].filter(Boolean) as Array<{ label: string; value: string }>)
    : []

  const hasAudioTokens = other?.ws || other?.audio

  return (
    <>
      {showTopupAuditSection && (
        <DetailSection
          icon={<ShieldCheck className='size-3.5' aria-hidden='true' />}
          iconTone='success'
          label={t('Top-up Audit Info')}
        >
          {topupAuditFields.map((field) => (
            <DetailRow
              key={field.label}
              label={field.label}
              value={field.value}
              mono
            />
          ))}
          {showLegacyTopupWarning && (
            <div className='text-warning flex items-start gap-1.5 text-xs'>
              <Info className='mt-0.5 size-3.5 shrink-0' aria-hidden='true' />
              <span>
                {t(
                  'This historical record predates audit-info tracking and cannot be backfilled. The current instance already records server IP, callback IP, payment method, and system version for new top-ups going forward.'
                )}
              </span>
            </div>
          )}
        </DetailSection>
      )}

      {quotaOperation && (
        <DetailSection label={t('Quota adjustment details')}>
          <AuditDetailFields fields={quotaOperation.fields} />
        </DetailSection>
      )}

      {manageOperator && (
        <DetailRow
          label={
            <span className='flex items-center gap-1.5'>
              <UserCog
                className='text-muted-foreground size-3.5'
                aria-hidden='true'
              />
              {t('Operator Admin')}
            </span>
          }
          value={manageOperator}
          mono
        />
      )}

      {showManageAuditSection && (
        <DetailSection
          icon={<ShieldCheck className='size-3.5' aria-hidden='true' />}
          iconTone='info'
          label={t('Operation Audit Info')}
        >
          {operationText != null && (
            <DetailRow label={t('Operation')} value={operationText} />
          )}
          {authMethodLabel !== '' && (
            <DetailRow
              label={t('Authentication Method')}
              value={authMethodLabel}
            />
          )}
          {changedFieldsText !== '' && (
            <DetailRow
              label={t('Changed Fields')}
              value={changedFieldsText}
            />
          )}
          {auditRoute?.method && auditRoute?.route && (
            <DetailRow
              label={t('Request')}
              value={`${auditRoute.method} ${auditRoute.route}`}
              mono
            />
          )}
          {auditRoute?.status != null && (
            <DetailRow
              label={t('Result')}
              value={
                auditRoute.success
                  ? `${t('Success')} (${auditRoute.status})`
                  : `${t('Failed')} (${auditRoute.status})`
              }
              mono
            />
          )}
        </DetailSection>
      )}

      {isLogin && loginAuditFields.length > 0 && (
        <DetailSection
          icon={<LogIn className='size-3.5' aria-hidden='true' />}
          iconTone='info'
          label={t('Login Info')}
        >
          {operationText != null && (
            <DetailRow label={t('Operation')} value={operationText} />
          )}
          {loginAuditFields.map((field) => (
            <DetailRow
              key={field.label}
              label={field.label}
              value={field.value}
              mono
            />
          ))}
        </DetailSection>
      )}

      {hasAudioTokens && other && (
        <DetailSection
          icon={<Headphones className='size-3.5' aria-hidden='true' />}
          iconTone='chart-4'
          label={t('Audio Tokens')}
        >
          {other.audio_input != null && other.audio_input > 0 && (
            <DetailRow
              label={t('Audio input')}
              value={formatTokens(other.audio_input)}
              mono
            />
          )}
          {other.audio_output != null && other.audio_output > 0 && (
            <DetailRow
              label={t('Audio output')}
              value={formatTokens(other.audio_output)}
              mono
            />
          )}
          {other.text_input != null && other.text_input > 0 && (
            <DetailRow
              label={t('Text Input')}
              value={formatTokens(other.text_input)}
              mono
            />
          )}
          {other.text_output != null && other.text_output > 0 && (
            <DetailRow
              label={t('Text Output')}
              value={formatTokens(other.text_output)}
              mono
            />
          )}
        </DetailSection>
      )}
    </>
  )
}

export function StreamAndParamOverrideSections(props: {
  other: LogOtherData | null
}) {
  const { t } = useTranslation()
  const { other } = props

  return (
    <>
      {other?.stream_status && other.stream_status.status !== 'ok' && (
        <DetailSection label={t('Stream Status')}>
          <DetailRow
            label={t('Status')}
            value={
              <StatusBadge
                label={other.stream_status.status || t('Error')}
                variant='red'
                size='sm'
                copyable={false}
              />
            }
          />
          {other.stream_status.end_reason && (
            <DetailRow
              label={t('End Reason')}
              value={other.stream_status.end_reason}
            />
          )}
          {(other.stream_status.error_count ?? 0) > 0 && (
            <DetailRow
              label={t('Soft Errors')}
              value={String(other.stream_status.error_count)}
            />
          )}
          {other.stream_status.end_error && (
            <DetailRow
              label={t('End Error')}
              value={other.stream_status.end_error}
            />
          )}
          {Array.isArray(other.stream_status.errors) &&
            other.stream_status.errors.length > 0 && (
              <pre className='bg-background/60 mt-1 max-h-32 overflow-y-auto rounded border p-2 font-mono text-[11px] leading-relaxed wrap-break-word whitespace-pre-wrap'>
                {other.stream_status.errors.join('\n')}
              </pre>
            )}
        </DetailSection>
      )}

      {(() => {
        let paramOverrides: string[] = []
        if (Array.isArray(other?.admin_info?.po)) {
          paramOverrides = other.admin_info.po
        } else if (Array.isArray(other?.po)) {
          paramOverrides = other.po
        }
        if (paramOverrides.length === 0) return null
        return (
          <DetailSection
            icon={<Settings2 className='size-3.5' aria-hidden='true' />}
            iconTone='chart-3'
            label={`${t('Param Override')} (${paramOverrides.length})`}
          >
            {(() => {
              const seenCounts = new Map<string, number>()
              return paramOverrides.filter(Boolean).map((line) => {
                const parsed = parseAuditLine(line)
                if (!parsed) return null
                const baseKey = `${parsed.action}-${parsed.content}`
                const count = (seenCounts.get(baseKey) ?? 0) + 1
                seenCounts.set(baseKey, count)
                return (
                  <div
                    key={`${baseKey}#${count}`}
                    className='bg-background/60 flex min-w-0 flex-col gap-1.5 rounded border p-2 sm:flex-row sm:items-start sm:gap-2'
                  >
                    <StatusBadge
                      variant='neutral'
                      label={getParamOverrideActionLabel(parsed.action, t)}
                      className='shrink-0 font-medium'
                      copyable={false}
                    />
                    <span className='min-w-0 font-mono text-[11px] leading-relaxed break-all sm:wrap-break-word'>
                      {parsed.content}
                    </span>
                  </div>
                )
              })
            })()}
          </DetailSection>
        )
      })()}
    </>
  )
}
