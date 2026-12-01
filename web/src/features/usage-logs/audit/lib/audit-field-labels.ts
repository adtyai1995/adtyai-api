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

import { mentionsRefund } from '@/lib/finance-display'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { ROLE } from '@/lib/roles'

import type { AuditLog } from '../api'

export const AUDIT_ROLE_NAMES: Record<number, string> = {
  [ROLE.GUEST]: 'guest',
  [ROLE.USER]: 'user',
  [ROLE.ADMIN]: 'admin',
  [ROLE.SUPER_ADMIN]: 'root',
}

export const USER_AUDIT_OBJECT_TYPES = new Set([
  'user',
  'admin.user',
  'adty.user',
  'adty.admin_permissions',
  'customer',
  'site_customer',
])

export const STAFF_AUDIT_OBJECT_TYPES = new Set([
  'staff',
  'site_staff',
  'site.staff',
])

export const POSITIVE_INTEGER_RE = /^[1-9]\d*$/

export function formatAuditObjectUserIdentity(entry: AuditLog): string {
  const objectType = entry.object_type?.trim().toLowerCase() ?? ''
  const isUserObject = USER_AUDIT_OBJECT_TYPES.has(objectType)
  const isStaffObject = STAFF_AUDIT_OBJECT_TYPES.has(objectType)
  if (!objectType || (!isUserObject && !isStaffObject)) {
    return ''
  }
  const objectUsername = entry.object_username?.trim() ?? ''
  const hasObjectUserId =
    entry.object_user_id !== undefined && entry.object_user_id > 0
  if (isStaffObject) {
    if (!hasObjectUserId && !objectUsername) {
      return ''
    }
    return formatUserIdentity(
      hasObjectUserId ? entry.object_user_id : undefined,
      objectUsername
    )
  }
  const objectId = entry.object_id?.trim() ?? ''
  const resolvedUserId = hasObjectUserId ? entry.object_user_id : objectId
  const hasPositiveUserId =
    hasObjectUserId || POSITIVE_INTEGER_RE.test(objectId)
  if (!hasPositiveUserId && !objectUsername) {
    return ''
  }
  return formatUserIdentity(resolvedUserId, objectUsername)
}

export function formatAuditObject(entry: AuditLog): string {
  if (mentionsRefund(entry.object_type)) return entry.object_id ?? ''
  const objectType = entry.object_type?.trim() ?? ''
  const objectId = entry.object_id?.trim() ?? ''
  const userIdentity = formatAuditObjectUserIdentity(entry)
  if (objectType && userIdentity) {
    return `${objectType} · ${userIdentity}`
  }
  return [objectType, objectId].filter(Boolean).join(' / ')
}

const AUDIT_FIELD_LABEL_KEYS: Record<string, string> = {
  status: 'Status',
  role: 'Role',
  changed_fields: 'Changed Fields',
  changed: 'State changed',
  count: 'Count',
  total: 'Total',
  requested_ids: 'Requested token IDs',
  returned_ids: 'Returned token IDs',
  requested_ids_truncated: 'Requested token IDs truncated',
  expired_time: 'Expiration Time',
  remain_quota: 'Remaining quota',
  unlimited_quota: 'Unlimited Quota',
  model_limits_enabled: 'Model limits enabled',
  model_limits: 'Model Limits',
  allow_ips: 'IP Whitelist (supports CIDR)',
  allow_user_quota_query: 'Allow querying user quota',
  auto_groups: 'Auto Group Chain',
  cross_group_retry: 'Cross-group retry',
  sourceId: 'Source ID',
  name: 'Name',
  username: 'Username',
  target_user_id: 'User ID',
  plan_id: 'Plan ID',
  plan_title: 'Plan Title',
  reset_count: 'Reset Count',
  user_count: 'User Count',
  advance_reset_time: 'Advance next reset time',
  bindingType: 'Binding Type',
  from: 'Previous value',
  to: 'New value',
  action: 'Operation',
  method: 'Authentication Method',
  key: 'Key',
  tag: 'Tag',
  group: 'Group',
  models: 'Models',
  type: 'Type',
  base_url: 'Base URL',
  quota: 'Quota',
  admin_info: 'Operator Admin',
  audit_info: 'Request',
  token_id: 'Token ID',
  token_ref: 'Token identifier',
  scopes: 'Permissions',
  previous_scopes: 'Previous permissions',
  expires_at: 'Expiration',
  required_scope: 'Required permission',
  failure_reason: 'Failure reason',
  legacy: 'Legacy token',
  revoked_access_tokens: 'Revoked access tokens',
  verification_method: 'Verification method',
  password_reset: 'Reset password',
  admin_permissions_updated: 'Admin permissions updated',
  provider_id: 'Provider ID',
}

export function auditFieldLabel(key: string, t: TFunction): string {
  if (key === 'id') return 'ID'
  const labelKey = AUDIT_FIELD_LABEL_KEYS[key]
  return labelKey ? t(labelKey) : key
}
