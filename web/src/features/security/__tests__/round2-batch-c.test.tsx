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
import { describe, expect, it } from 'vitest'

import { formatCheckedTimestamp } from '@/features/model-status/lib/channel-status'
import { isSecurityBoundaryOptionKey } from '@/features/system-settings/lib/security-boundary-options'
import { getDefaultTimeRange } from '@/features/usage-logs/lib/utils'
import { formatShanghai, formatShanghaiUnix } from '@/lib/dayjs'
import { formatDateTimeStr, formatTimestampToDate } from '@/lib/format'
import { api } from '@/lib/http-client'
import { isPureSiteOwnerAccount, ROLE } from '@/lib/roles'

describe('Round 2 Batch C frontend hardening', () => {
  it('does not throw AuthRotationError when acceptAuthRotation receives relogin_required or plain backup_codes', async () => {
    const reloginRes = await api.post(
      '/api/user/2fa/enable',
      {},
      {
        acceptAuthRotation: true,
        adapter: async (config) => ({
          data: {
            success: true,
            data: { committed: true, relogin_required: true },
          },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        }),
      }
    )
    expect(reloginRes.data.data.relogin_required).toBe(true)

    const backupRes = await api.post(
      '/api/user/2fa/backup_codes',
      {},
      {
        acceptAuthRotation: true,
        adapter: async (config) => ({
          data: {
            success: true,
            data: { backup_codes: ['CODE-1111', 'CODE-2222'] },
          },
          status: 200,
          statusText: 'OK',
          headers: {},
          config,
        }),
      }
    )
    expect(backupRes.data.data.backup_codes).toEqual(['CODE-1111', 'CODE-2222'])
  })

  it('matches all backend security-boundary option prefixes and keys', () => {
    const protectedKeys = [
      'fetch_setting.allow_private',
      'quota_setting.new_user_quota',
      'adty_epay_setting.timeout_minutes',
      'adty_topup_setting.min_amount',
      'adty_site_setting.custom_key',
      'adty_bepusdt.enabled',
      'tool_price_setting.prices',
      'SelfUseModeEnabled',
      'HomePageContent',
    ]
    for (const key of protectedKeys) {
      expect(isSecurityBoundaryOptionKey(key)).toBe(true)
    }
    expect(isSecurityBoundaryOptionKey('Footer')).toBe(false)
  })

  it('computes getDefaultTimeRange start at Asia/Shanghai midnight (16:00 UTC)', () => {
    const { start, end } = getDefaultTimeRange()
    expect(start.getUTCHours()).toBe(16)
    expect(start.getUTCMinutes()).toBe(0)
    expect(start.getUTCSeconds()).toBe(0)
    expect(start.getUTCMilliseconds()).toBe(0)
    expect(end.getTime()).toBeGreaterThan(start.getTime())
  })

  it('locks display timestamps and exported date strings to Asia/Shanghai (UTC+8)', () => {
    // 2026-06-01T16:30:45Z === 2026-06-02 00:30:45 Asia/Shanghai
    const utcSeconds = Math.floor(Date.UTC(2026, 5, 1, 16, 30, 45) / 1000)
    const utcDate = new Date(utcSeconds * 1000)

    expect(formatTimestampToDate(utcSeconds)).toBe('2026-06-02 00:30:45')
    expect(formatDateTimeStr(utcDate)).toBe('2026-06-02 00:30:45')
    expect(formatShanghai(utcDate, 'YYYYMMDD')).toBe('20260602')
    expect(formatShanghaiUnix(utcSeconds, 'MM-DD HH:mm:ss')).toBe(
      '06-02 00:30:45'
    )
    expect(formatCheckedTimestamp(utcSeconds)).toBe('2026-06-02 00:30:45')
  })

  it('treats archived site owners as pure site owners for sidebar exemption', () => {
    expect(
      isPureSiteOwnerAccount({
        role: ROLE.USER,
        adty_site_owner: false,
        adty_archived_site_owner: true,
      })
    ).toBe(true)
    expect(
      isPureSiteOwnerAccount({
        role: ROLE.ADMIN,
        adty_site_owner: false,
        adty_archived_site_owner: true,
      })
    ).toBe(false)
  })
})
