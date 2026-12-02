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

export type ClosingSiteInfo = {
  siteId: number
  closeExecuteAt: number
  closeRevision: number
  mainSiteUrl: string
}

function sanitizeSafeHttpUrl(raw: unknown): string {
  if (typeof raw !== 'string') return ''
  const trimmed = raw.trim()
  if (!trimmed) return ''
  try {
    const parsed = new URL(trimmed)
    if (parsed.protocol === 'https:' || parsed.protocol === 'http:') {
      return parsed.toString()
    }
  } catch {
    return ''
  }
  return ''
}

export function resolveClosingSiteInfo(
  adtySite: Record<string, unknown> | null | undefined
): ClosingSiteInfo | null {
  if (!adtySite || adtySite.status !== 'closing') return null
  const siteId = Number(adtySite.id ?? 0)
  const closeExecuteAt = Number(adtySite.close_execute_at ?? 0)
  if (!Number.isFinite(siteId) || siteId <= 0) return null
  if (!Number.isFinite(closeExecuteAt) || closeExecuteAt <= 0) return null
  const rawRev = Number(adtySite.close_revision ?? 1)
  const closeRevision = Number.isFinite(rawRev) && rawRev > 0 ? rawRev : 1
  return {
    siteId,
    closeExecuteAt,
    closeRevision,
    mainSiteUrl: sanitizeSafeHttpUrl(adtySite.main_site_url),
  }
}

export function buildSiteCloseAckKey(
  siteId: number,
  closeRevision: number,
  userId: number
): string {
  return `adty_site_close_ack:${siteId}:${closeRevision}:${userId}`
}

export function formatClosingCountdown(
  closeExecuteAtSeconds: number,
  nowMs: number,
  t: (key: string, opts?: Record<string, unknown>) => string
): string {
  const remainingSec = Math.max(
    0,
    Math.floor(closeExecuteAtSeconds - nowMs / 1000)
  )
  if (remainingSec < 60) {
    return t('Less than 1 minute')
  }
  const days = Math.floor(remainingSec / 86400)
  const hours = Math.floor((remainingSec % 86400) / 3600)
  const minutes = Math.floor((remainingSec % 3600) / 60)
  if (days > 0) {
    return t('{{days}}d {{hours}}h', { days, hours })
  }
  return t('{{hours}}h {{minutes}}m', { hours, minutes })
}

export function readSiteCloseAck(key: string): boolean {
  try {
    return (
      typeof localStorage !== 'undefined' && localStorage.getItem(key) === '1'
    )
  } catch {
    return false
  }
}

export function writeSiteCloseAck(key: string): void {
  try {
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(key, '1')
    }
  } catch {
    // Ignore storage quota or private-mode errors.
  }
}
