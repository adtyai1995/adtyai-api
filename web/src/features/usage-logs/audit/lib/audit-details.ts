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
import type { TFunction } from 'i18next'

import type { PermissionResourceDef } from '@/lib/admin-permissions'
import { mentionsRefund } from '@/lib/finance-display'
import { formatTimestampToDate } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { loginMethodLabel } from '@/lib/login-session-utils'

import { renderAuditContent } from '../../lib/format'
import { buildQuotaAuditOperation } from '../../lib/quota-audit-operation'
import type { LogOtherData } from '../../types'
import type { AuditLog } from '../api'
import {
  AUDIT_ROLE_NAMES,
  auditFieldLabel,
  formatAuditObject,
  formatAuditObjectUserIdentity,
  POSITIVE_INTEGER_RE,
  STAFF_AUDIT_OBJECT_TYPES,
  USER_AUDIT_OBJECT_TYPES,
} from './audit-field-labels'
import {
  buildTokenAuditOperation,
  type AuditDetailField,
} from './token-audit-operation'

export { auditFieldLabel, formatAuditObject }
export type { AuditDetailField }

type AuditDetailOptions = {
  // Labels for stored access token scopes; omitted until they have loaded.
  scopeResources?: PermissionResourceDef[]
}

export function isAuditDetailObject(
  value: unknown
): value is Record<string, unknown> {
  return value !== null && typeof value === 'object' && !Array.isArray(value)
}

function readAuditId(value: unknown): number | string | undefined {
  if (typeof value === 'number' && Number.isFinite(value) && value !== 0) {
    return value
  }
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (trimmed !== '' && Number(trimmed) !== 0) {
      return trimmed
    }
  }
  return undefined
}

// Groups stored access token scopes by resource. Scopes missing from the
// dictionary are only counted, so a raw scope key never reaches the reader.
function describeAccessTokenScopes(
  scopes: string[],
  resources: PermissionResourceDef[] | undefined,
  t: TFunction
): unknown {
  const granted = new Set(scopes.filter((scope) => !mentionsRefund(scope)))
  if (!resources) return t('{{count}} permissions', { count: granted.size })
  const matched = new Set<string>()
  const rows: Record<string, string> = {}
  for (const resource of resources) {
    const labels: string[] = []
    for (const action of resource.actions) {
      const scope = `${resource.resource}:${action.action}`
      if (!granted.has(scope) || matched.has(scope)) continue
      matched.add(scope)
      labels.push(t(action.label_key))
    }
    if (labels.length) rows[t(resource.label_key)] = labels.join(', ')
  }
  const unavailable = granted.size - matched.size
  if (!unavailable) return rows
  const note = t('{{count}} permissions are no longer available', {
    count: unavailable,
  })
  if (!matched.size) return note
  rows[t('Other')] = note
  return rows
}

function buildAuditOperationAndSummary(entry: AuditLog, t: TFunction) {
  const metadata = isAuditDetailObject(entry.other) ? entry.other : {}
  const op = isAuditDetailObject(metadata.op) ? metadata.op : {}
  const action = typeof op.action === 'string' ? op.action : entry.action || ''
  const params = isAuditDetailObject(op.params) ? { ...op.params } : {}
  const tokenOperation = buildTokenAuditOperation(
    action,
    params,
    entry.success,
    t
  )
  const quotaOperation = buildQuotaAuditOperation(
    action,
    params,
    entry.success,
    t
  )
  const operation = tokenOperation ?? quotaOperation
  const summaryParams: NonNullable<NonNullable<LogOtherData['op']>['params']> =
    {}
  for (const [key, value] of Object.entries(params)) {
    if (
      typeof value === 'string' ||
      typeof value === 'number' ||
      typeof value === 'boolean'
    ) {
      summaryParams[key] = value
    } else if (
      Array.isArray(value) &&
      value.every((item) => typeof item === 'string')
    ) {
      summaryParams[key] = value
    }
  }
  if (typeof summaryParams.method === 'string') {
    summaryParams.method = loginMethodLabel(summaryParams.method, t)
  }
  if (
    typeof summaryParams.role === 'number' &&
    [0, 1, 10, 100].includes(summaryParams.role)
  ) {
    summaryParams.role = AUDIT_ROLE_NAMES[summaryParams.role]
  }

  let fallback = t('Operation audit')
  if (entry.category === 'login') fallback = t('Login')
  if (entry.category === 'security') fallback = t('Account security')
  if (entry.category === 'access_token') fallback = t('Access Token')
  const renderedSummary =
    renderAuditContent(
      {
        op: { action, params: summaryParams },
        audit_info: {
          method: entry.method,
          route: entry.route,
          path: entry.route,
          status: entry.status,
          success: entry.success,
        },
      },
      t
    ) || (entry.content && entry.content !== action ? entry.content : fallback)

  return {
    metadata,
    action,
    params,
    tokenOperation,
    quotaOperation,
    operation,
    summary:
      operation?.summary ??
      (mentionsRefund(renderedSummary)
        ? t('Operation audit')
        : renderedSummary),
  }
}

interface AuditRowSummary {
  summary: string
  searchText: string
  operation:
    | ReturnType<typeof buildTokenAuditOperation>
    | ReturnType<typeof buildQuotaAuditOperation>
}

const rowSummaryCache = new WeakMap<
  AuditLog,
  { language: string; value: AuditRowSummary }
>()

/**
 * Lightweight cached row summary for table rendering and search accessor so
 * rows avoid recomputing the full audit detail tree on every render.
 */
export function getCachedAuditRowSummary(
  entry: AuditLog,
  t: TFunction,
  language: string
): AuditRowSummary {
  const cached = rowSummaryCache.get(entry)
  if (cached && cached.language === language) {
    return cached.value
  }
  const { summary, operation } = buildAuditOperationAndSummary(entry, t)
  const value: AuditRowSummary = {
    summary,
    searchText: [summary, operation?.description].filter(Boolean).join(' · '),
    operation,
  }
  rowSummaryCache.set(entry, { language, value })
  return value
}

export function buildAuditDetails(
  entry: AuditLog,
  t: TFunction,
  options: AuditDetailOptions = {}
) {
  const metadataUnavailable =
    entry.other != null && !isAuditDetailObject(entry.other)
  const {
    metadata,
    action,
    params,
    tokenOperation,
    quotaOperation,
    operation,
    summary,
  } = buildAuditOperationAndSummary(entry, t)

  const admin = isAuditDetailObject(metadata.admin_info)
    ? metadata.admin_info
    : {}
  const actorName =
    typeof admin.admin_username === 'string'
      ? admin.admin_username
      : entry.username
  const actorId =
    typeof admin.admin_id === 'number' || typeof admin.admin_id === 'string'
      ? admin.admin_id
      : entry.user_id
  const hasActorId =
    actorId !== undefined &&
    actorId !== null &&
    String(actorId).trim() !== '' &&
    Number(actorId) !== 0
  const actor =
    hasActorId || actorName?.trim()
      ? formatUserIdentity(actorId, actorName)
      : ''
  let actorRole = ''
  if ([1, 10, 100].includes(entry.actor_role)) {
    actorRole = AUDIT_ROLE_NAMES[entry.actor_role]
  }
  const authMethod =
    entry.auth_method ||
    (typeof admin.auth_method === 'string' ? admin.auth_method : '')
  let authentication = authMethod
  if (authMethod === 'session') authentication = t('Session')
  else if (authMethod === 'access_token') authentication = t('Access Token')
  else if (authMethod) authentication = loginMethodLabel(authMethod, t)

  const objectType = entry.object_type?.trim().toLowerCase() ?? ''
  const isPureUserObject = USER_AUDIT_OBJECT_TYPES.has(objectType)
  const isUserObject =
    isPureUserObject || STAFF_AUDIT_OBJECT_TYPES.has(objectType)

  let targetName = ''
  if (typeof params.name === 'string' && params.name.trim()) {
    targetName = params.name
  } else if (typeof params.username === 'string' && params.username.trim()) {
    targetName = params.username
  } else if (isUserObject && entry.object_username?.trim()) {
    targetName = entry.object_username.trim()
  }

  const paramId = readAuditId(params.id)
  const paramTargetUserId = readAuditId(params.target_user_id)
  let targetId: number | string | undefined = paramId ?? paramTargetUserId
  if (
    targetId === undefined &&
    isUserObject &&
    entry.object_user_id !== undefined &&
    entry.object_user_id > 0
  ) {
    targetId = entry.object_user_id
  }
  if (targetId === undefined && isPureUserObject) {
    const objectId = entry.object_id?.trim() ?? ''
    if (POSITIVE_INTEGER_RE.test(objectId)) {
      targetId = objectId
    }
  }

  let target =
    targetId !== undefined || targetName.trim()
      ? formatUserIdentity(targetId, targetName)
      : ''
  if (target) {
    delete params.id
    if (
      paramTargetUserId !== undefined &&
      (paramId === undefined || String(paramTargetUserId) === String(paramId))
    ) {
      delete params.target_user_id
    }
    delete params.name
    delete params.username
  } else {
    target = formatAuditObjectUserIdentity(entry)
  }

  const fields: AuditDetailField[] = []
  if (
    Array.isArray(params.changed_fields) &&
    params.changed_fields.every((field) => typeof field === 'string')
  ) {
    let changes = t('Field change details were not recorded')
    if (params.changed_fields.length) {
      changes = params.changed_fields
        .map((field) => auditFieldLabel(field, t))
        .join(', ')
    }
    fields.push({
      label: t('Changed Fields'),
      value: changes,
    })
    delete params.changed_fields
  }
  if (action.startsWith('channel.') && typeof params.status === 'number') {
    if (params.status === 1) params.status = t('Enabled')
    else if (params.status === 2) params.status = t('Disabled')
    else if (params.status === 3) params.status = t('Auto Disabled')
  }
  if (
    typeof params.role === 'number' &&
    [0, 1, 10, 100].includes(params.role)
  ) {
    params.role = AUDIT_ROLE_NAMES[params.role]
  }
  if (typeof params.method === 'string') {
    params.method = loginMethodLabel(params.method, t)
  }
  if (typeof params.verification_method === 'string') {
    params.verification_method = loginMethodLabel(params.verification_method, t)
  }
  for (const key of ['scopes', 'previous_scopes']) {
    const scopes = params[key]
    if (
      !Array.isArray(scopes) ||
      !scopes.every((scope) => typeof scope === 'string')
    ) {
      continue
    }
    fields.push({
      label: auditFieldLabel(key, t),
      value: describeAccessTokenScopes(scopes, options.scopeResources, t),
    })
    delete params[key]
  }
  if (typeof params.expires_at === 'number') {
    fields.push({
      label: t('Expiration'),
      value: params.expires_at
        ? formatTimestampToDate(params.expires_at, 'seconds')
        : t('Never expires'),
    })
    delete params.expires_at
  }
  if (
    entry.category === 'access_token' &&
    typeof params.failure_reason === 'string'
  ) {
    const reasons: Record<string, string> = {
      expired: t('Access token expired'),
      scope_denied: t('The access token lacks the required permission'),
      route_undeclared: t('Access tokens cannot use this feature'),
      session_required: t('This feature requires signing in to the dashboard'),
    }
    params.failure_reason =
      reasons[params.failure_reason] ?? params.failure_reason
  }
  if (
    action === 'channel.status_update_batch' &&
    typeof params.count === 'number' &&
    typeof params.total === 'number'
  ) {
    fields.push({
      label: t('Changed / Total'),
      value: `${params.count} / ${params.total}`,
    })
    delete params.count
    delete params.total
  }
  for (const [key, value] of Object.entries(params)) {
    if (
      mentionsRefund(key) ||
      (typeof value === 'string' && mentionsRefund(value))
    ) {
      continue
    }
    fields.push({ label: auditFieldLabel(key, t), value })
  }
  if (
    typeof metadata.login_method === 'string' &&
    params.method === undefined
  ) {
    fields.push({
      label: t('Login Method'),
      value: loginMethodLabel(metadata.login_method, t),
    })
  }

  const extra = { ...metadata }
  delete extra.op
  delete extra.admin_info
  delete extra.audit_info
  delete extra.login_method
  delete extra.user_agent
  const adminExtra = { ...admin }
  for (const key of [
    'admin_id',
    'admin_username',
    'admin_role',
    'auth_method',
  ]) {
    delete adminExtra[key]
  }
  if (Object.keys(adminExtra).length) extra.admin_info = adminExtra
  if (isAuditDetailObject(metadata.audit_info)) {
    const auditExtra = { ...metadata.audit_info }
    for (const key of ['method', 'route', 'path', 'status', 'success']) {
      delete auditExtra[key]
    }
    if (Object.keys(auditExtra).length) extra.audit_info = auditExtra
  }
  return {
    summary,
    tokenOperation,
    quotaOperation,
    operation,
    actor,
    actorRole,
    target,
    authentication,
    fields,
    extra,
    metadataUnavailable,
  }
}
