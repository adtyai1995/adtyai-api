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
import { ADTY_PERMISSIONS, type AdtyPermission } from '@/lib/adty-permissions'

import type {
  MetadataSyncCandidate,
  MetadataSyncField,
  MetadataSyncSelection,
} from '../../types'

export const SYNC_FIELD_LABELS: Record<MetadataSyncField, string> = {
  description: 'Description',
  icon: 'Icon',
  tags: 'Tags',
  vendor: 'Vendor',
  endpoints: 'Custom endpoints',
  name_rule: 'Match Type',
  status: 'Model square visibility',
}

export const SYNC_REASON_LABELS = {
  create: 'New metadata',
  update: 'Metadata changes',
  unchanged: 'No changes',
  blocked: 'Metadata sync disabled',
  missing_upstream: 'Not found upstream',
  missing_vendor: 'Upstream vendor missing',
} as const

export const SYNC_WIZARD_STEPS = [
  'Select models',
  'Preview fields',
  'Confirm changes',
  'Sync results',
] as const

export const SYNC_WIZARD_PAGE_SIZE = 20

export function isMetadataSyncable(item: MetadataSyncCandidate): boolean {
  return item.kind === 'create' || item.kind === 'update'
}

export function metadataSyncPermissions(
  selections: MetadataSyncSelection[],
  candidates: MetadataSyncCandidate[]
): AdtyPermission[] {
  const permissions: AdtyPermission[] = []
  if (
    selections.some(
      (selection) =>
        selection.create ||
        (selection.fields.includes('vendor') &&
          Boolean(
            candidates.find(
              (candidate) => candidate.model_name === selection.model_name
            )?.vendor_to_create
          ))
    )
  ) {
    permissions.push(ADTY_PERMISSIONS.MODEL_CREATE)
  }
  if (
    selections.some(
      (selection) => !selection.create && selection.fields.length > 0
    )
  ) {
    permissions.push(ADTY_PERMISSIONS.MODEL_WRITE)
  }
  if (
    selections.some((selection) => {
      const candidate = candidates.find(
        (item) => item.model_name === selection.model_name
      )
      const statusField = candidate?.fields.find(
        (field) => field.field === 'status'
      )
      const upstreamStatus =
        candidate?.upstream?.status ?? statusField?.upstream
      if (upstreamStatus !== 0) {
        return false
      }
      return selection.create || selection.fields.includes('status')
    })
  ) {
    permissions.push(ADTY_PERMISSIONS.MODEL_DELETE)
  }
  return permissions
}

export function getSyncFieldImpact(
  field: MetadataSyncField,
  t: (key: string) => string
): string {
  if (field === 'name_rule') {
    return t(
      'Changes which model names inherit this metadata. Prices are not inherited.'
    )
  }
  if (field === 'status') {
    return t(
      'Changes visibility in the model square. Channel status and existing API access are unchanged.'
    )
  }
  if (field === 'endpoints') {
    return t('Changes declared endpoint types and custom paths shown to users.')
  }
  return ''
}

export function formatSyncFieldValue(
  field: MetadataSyncField,
  value: string | number,
  t: (key: string) => string
): string {
  if (field === 'status') {
    return value === 1 ? t('Shown') : t('Not shown')
  }
  if (field === 'name_rule') {
    return (
      [t('Exact'), t('Prefix'), t('Contains'), t('Suffix')][Number(value)] ??
      String(value)
    )
  }
  return String(value || '—')
}
