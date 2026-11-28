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

export type NotificationKind = 'platform' | 'system' | 'maintenance' | 'rules'

export const notificationKindLabels: Record<NotificationKind, string> = {
  platform: 'Platform announcement',
  system: 'System notification',
  maintenance: 'Maintenance notification',
  rules: 'Operating rules update',
}

export const notificationAudienceLabels: Record<string, string> = {
  all_users: 'All users',
  all_sites: 'All sites',
  site: 'Selected site',
  team: 'Specific team',
  user: 'Specific user',
  main_users: 'Main-site users',
  all_site_owners: 'All subsite owners',
  site_users: 'Subsite users',
  main_teams: 'Main-site teams',
  site_teams: 'Subsite team users',
}

const customerAudienceLabels: Record<string, string> = {
  all_users: 'All users',
  all_sites: 'All users',
  site: 'All users',
  main_users: 'All users',
  site_users: 'All users',
  team: 'Team',
  main_teams: 'Team',
  site_teams: 'Team',
  user: 'Specific user',
  all_site_owners: 'Announcement',
  all: 'All users',
  multi: 'All users',
}

export function parseTargetStringList(value: unknown): string[] {
  if (Array.isArray(value)) {
    return value
      .filter((item): item is string => typeof item === 'string')
      .map((item) => item.trim())
      .filter(Boolean)
  }
  if (typeof value === 'string') {
    const trimmed = value.trim()
    if (!trimmed) return []
    try {
      const parsed: unknown = JSON.parse(trimmed)
      if (Array.isArray(parsed)) {
        return parsed
          .filter((item): item is string => typeof item === 'string')
          .map((item) => item.trim())
          .filter(Boolean)
      }
    } catch {
      return []
    }
  }
  return []
}

export function parseTargetSiteIdList(value: unknown): number[] {
  let raw: unknown[] = []
  if (Array.isArray(value)) {
    raw = value
  } else if (typeof value === 'string') {
    const trimmed = value.trim()
    if (!trimmed) return []
    try {
      const parsed: unknown = JSON.parse(trimmed)
      if (Array.isArray(parsed)) {
        raw = parsed
      }
    } catch {
      return []
    }
  }
  const out: number[] = []
  for (const item of raw) {
    const id = typeof item === 'number' ? item : Number(item)
    if (Number.isInteger(id) && id > 0 && !out.includes(id)) {
      out.push(id)
    }
  }
  return out
}

export interface FormatNotificationRecipientsOptions {
  /**
   * White-label reader mode for end-user notification popovers/inboxes:
   * hides platform-subsite hierarchy and cross-site names/IDs.
   */
  readerMode?: 'admin' | 'customer'
}

export function formatNotificationRecipients(
  row: {
    audience?: string
    target_audiences?: string[] | string
    target_site_name?: string
    target_site_names?: string[]
    target_site_ids?: number[] | string
    target_team_id?: number
    target_user_id?: number
  },
  t: TFunction,
  options?: FormatNotificationRecipientsOptions
): string {
  const parsedAudiences = parseTargetStringList(row.target_audiences)
  if (options?.readerMode === 'customer') {
    if (parsedAudiences.length > 0) {
      const labels: string[] = []
      for (const aud of parsedAudiences) {
        const key = Object.hasOwn(customerAudienceLabels, aud)
          ? customerAudienceLabels[aud]
          : 'Announcement'
        const label = t(key)
        if (!labels.includes(label)) {
          labels.push(label)
        }
      }
      return labels.join(' · ')
    }
    if (!row.audience) return ''
    if (Object.hasOwn(customerAudienceLabels, row.audience)) {
      return t(customerAudienceLabels[row.audience])
    }
    return t('Announcement')
  }

  const parsedSiteIds = parseTargetSiteIdList(row.target_site_ids)
  if (parsedAudiences.length > 0) {
    const labels = parsedAudiences.map((aud) => {
      if (aud === 'site_users') {
        if (
          Array.isArray(row.target_site_names) &&
          row.target_site_names.length > 0
        ) {
          return `${t(notificationAudienceLabels.site_users)} (${row.target_site_names.join(', ')})`
        }
        if (row.target_site_name) {
          return `${t(notificationAudienceLabels.site_users)} (${row.target_site_name})`
        }
        if (parsedSiteIds.length > 0) {
          return `${t(notificationAudienceLabels.site_users)} (${parsedSiteIds.map((id) => `#${id}`).join(', ')})`
        }
      }
      const key = notificationAudienceLabels[aud]
      return key ? t(key) : aud
    })
    return labels.join(' · ')
  }

  if (row.audience === 'site') {
    return row.target_site_name || t(notificationAudienceLabels.site)
  }
  if (row.audience === 'team') {
    const teamId =
      row.target_team_id || (row.target_site_name ?? '').replace(/^team:/, '')
    return `${t(notificationAudienceLabels.team)} #${teamId}`
  }
  if (row.audience === 'user') {
    const userId =
      row.target_user_id || (row.target_site_name ?? '').replace(/^user:/, '')
    return `${t(notificationAudienceLabels.user)} #${userId}`
  }
  if (row.audience && Object.hasOwn(notificationAudienceLabels, row.audience)) {
    return t(notificationAudienceLabels[row.audience])
  }
  return row.audience ?? ''
}
