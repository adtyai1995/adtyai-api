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

import { auditFieldLabel } from './audit-field-labels'

export type AuditDetailField = {
  label: string
  value: unknown
  copyable?: boolean
}

const TOKEN_AUDIT_OPERATIONS: Record<
  string,
  { labelKey: string; namedKey?: string }
> = {
  'token.create': {
    labelKey: 'Create API token',
    namedKey: 'Create API token “{{name}}”',
  },
  'token.update': {
    labelKey: 'Update API token',
    namedKey: 'Update API token “{{name}}”',
  },
  'token.status_update': {
    labelKey: 'Update API token',
    namedKey: 'Update API token “{{name}}”',
  },
  'token.delete': {
    labelKey: 'Delete API token',
    namedKey: 'Delete API token “{{name}}”',
  },
  'token.key_view': {
    labelKey: 'View API token key',
    namedKey: 'View key for API token “{{name}}”',
  },
  'token.delete_batch': { labelKey: 'Batch delete API tokens' },
  'token.key_view_batch': { labelKey: 'View API token keys in batch' },
}

export function buildTokenAuditOperation(
  action: string,
  params: Record<string, unknown>,
  success: boolean,
  t: TFunction
) {
  const operation = TOKEN_AUDIT_OPERATIONS[action]
  if (!operation) return null

  const fields: AuditDetailField[] = []
  let headline = t(operation.labelKey)
  let summary = headline
  let identifier = ''
  let description = ''

  if (operation.namedKey) {
    const name =
      typeof params.name === 'string' && params.name.trim() ? params.name : ''
    let id = ''
    if (typeof params.id === 'number' && Number.isFinite(params.id)) {
      id = String(params.id)
    } else if (typeof params.id === 'string' && params.id.trim()) {
      id = params.id
    }
    if (name) {
      headline = t(operation.namedKey, { name })
      fields.push({ label: t('Token Name'), value: name })
    }
    summary = headline
    if (id) {
      identifier = t('(ID: {{id}})', { id })
      summary = t('{{operation}} (ID: {{id}})', { operation: headline, id })
      fields.push({ label: t('Token ID'), value: id, copyable: true })
    }
    if (!name && !id) {
      headline = `${headline} · ${t('Target not recorded')}`
      summary = headline
      fields.push({ label: t('Target'), value: t('Target not recorded') })
    }
  }

  if (success && action === 'token.update') {
    const changed = params.changed_fields
    description = t('Field change details were not recorded')
    let changes = description
    if (
      Array.isArray(changed) &&
      changed.every((field) => typeof field === 'string')
    ) {
      changes = changed.length
        ? changed.map((field) => auditFieldLabel(field, t)).join(', ')
        : t('No changes')
      description = changed.length
        ? t('Changed fields: {{fields}}', { fields: changes })
        : changes
    }
    fields.push({ label: t('Changed Fields'), value: changes })
  }

  if (success && action === 'token.status_update') {
    const statuses: Record<string, string> = {
      '1': t('Enabled'),
      '2': t('Disabled'),
      '3': t('Expired'),
      '4': t('Exhausted'),
    }
    const states = [params.from, params.to].map((value) => {
      if (typeof value !== 'number' && typeof value !== 'string') return ''
      const status = String(value)
      return statuses[status] || status
    })
    if (!states[0] && !states[1]) {
      description = t('Field change details were not recorded')
    } else if (states[0] && states[0] === states[1]) {
      description = t('State unchanged: {{status}}', { status: states[0] })
    } else {
      description = `${states[0] || t('Not recorded')} → ${states[1] || t('Not recorded')}`
    }
    fields.push({ label: t('Status change'), value: description })
  }

  if (!operation.namedKey) {
    const total =
      typeof params.total === 'number' &&
      Number.isFinite(params.total) &&
      params.total >= 0
        ? params.total
        : undefined
    const processed =
      success &&
      typeof params.count === 'number' &&
      Number.isFinite(params.count) &&
      params.count >= 0
        ? params.count
        : undefined
    if (total !== undefined) {
      description = t('Requested: {{total}}', { total })
      fields.push({ label: t('Requested items'), value: total })
    }
    if (processed !== undefined) {
      if (action === 'token.delete_batch') {
        description =
          total === undefined
            ? t('Deleted: {{processed}}', { processed })
            : t('Requested: {{total}} · Deleted: {{processed}}', {
                total,
                processed,
              })
        fields.push({ label: t('Deleted tokens'), value: processed })
      } else {
        description =
          total === undefined
            ? t('Returned: {{processed}}', { processed })
            : t('Requested: {{total}} · Returned: {{processed}}', {
                total,
                processed,
              })
        fields.push({ label: t('Returned keys'), value: processed })
      }
    }
    for (const key of ['requested_ids', 'returned_ids']) {
      if (key === 'returned_ids' && !success) continue
      const ids = params[key]
      if (ids === undefined) continue
      const valid =
        Array.isArray(ids) &&
        ids.every((id) => typeof id === 'number' || typeof id === 'string')
      let value = t('Not recorded')
      if (valid) value = ids.length ? ids.join(', ') : t('None')
      fields.push({
        label: auditFieldLabel(key, t),
        value,
        copyable: valid && ids.length > 0,
      })
      if (
        key === 'requested_ids' &&
        valid &&
        params.requested_ids_truncated === true
      ) {
        const note =
          total === undefined
            ? t('Only the first {{shown}} IDs were recorded', {
                shown: ids.length,
              })
            : t(
                'Only the first {{shown}} IDs were recorded ({{total}} requested)',
                { shown: ids.length, total }
              )
        fields.push({ label: t('Note'), value: note })
      }
    }
  }

  return { headline, summary, identifier, description, fields }
}
