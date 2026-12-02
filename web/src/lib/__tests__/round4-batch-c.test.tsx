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
// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { DateTimePicker } from '@/components/datetime-picker'
import { getFirstAccessibleSiteAdminSection } from '@/features/reseller/admin/sections'
import { TwoFACard } from '@/features/security/components/two-fa-card'
import { ADTY_PERMISSIONS } from '@/lib/adty-permissions'
import { ROLE } from '@/lib/roles'
import {
  computeTimeRange,
  formatChartTime,
  formatDateTimeObject,
} from '@/lib/time'
import type { AuthUser } from '@/stores/auth-store'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('@/features/security/hooks/use-two-fa', () => ({
  useTwoFA: () => ({
    status: { enabled: true, locked: false, backup_codes_remaining: 5 },
    loading: false,
    error: null,
    refetch: vi.fn(),
  }),
}))

vi.mock('@/features/security/hooks/use-two-fa-setup', () => ({
  useTwoFASetup: () => ({
    active: false,
    start: vi.fn(),
    verificationDialogProps: {
      open: false,
      onOpenChange: vi.fn(),
      request: null,
      onVerified: vi.fn(),
    },
    setupDialogProps: {
      open: false,
      onOpenChange: vi.fn(),
      setupData: null,
      onSuccess: vi.fn(),
    },
  }),
}))

vi.mock('@/features/auth/secure-verification', () => ({
  SecureVerificationDialog: () => null,
}))

vi.mock('@/features/security/components/dialogs/two-fa-setup-dialog', () => ({
  TwoFASetupDialog: () => null,
}))

vi.mock('@/features/security/components/dialogs/two-fa-disable-dialog', () => ({
  TwoFADisableDialog: () => null,
}))

vi.mock('@/features/security/components/dialogs/two-fa-backup-dialog', () => ({
  TwoFABackupDialog: () => null,
}))

afterEach(() => {
  cleanup()
})

function makeAdmin(
  perms: Array<{ resource: string; action: string }>
): AuthUser {
  const adminPermissions: Record<string, Record<string, boolean>> = {}
  for (const perm of perms) {
    const bucket = adminPermissions[perm.resource] ?? {}
    bucket[perm.action] = true
    adminPermissions[perm.resource] = bucket
  }
  return {
    id: 42,
    username: 'r4_admin',
    role: ROLE.ADMIN,
    permissions: { admin_permissions: adminPermissions },
  } as unknown as AuthUser
}

describe('Round 4 Batch C regressions', () => {
  it('locks time helpers to fixed Asia/Shanghai (UTC+8) across UTC day boundaries', () => {
    // 2026-06-01 16:30:00 UTC === 2026-06-02 00:30:00 CST (+08:00)
    const crossDayUtc = new Date(Date.UTC(2026, 5, 1, 16, 30, 0))
    const ts = Math.floor(crossDayUtc.getTime() / 1000)

    expect(formatDateTimeObject(crossDayUtc)).toBe('2026-06-02 00:30:00')
    expect(formatChartTime(ts, 'day')).toBe('06-02')
    expect(formatChartTime(ts, 'hour')).toBe('06-02 00:00')
    expect(formatChartTime(ts, 'week')).toBe('06-02 - 06-08')

    const range = computeTimeRange(1, crossDayUtc, crossDayUtc, true)
    // Start of 2026-06-02 in Asia/Shanghai is 2026-06-01 16:00:00 UTC.
    expect(range.start_timestamp).toBe(Date.UTC(2026, 5, 1, 16, 0, 0) / 1000)
    // End of 2026-06-02 in Asia/Shanghai is 2026-06-02 15:59:59 UTC.
    expect(range.end_timestamp).toBe(Date.UTC(2026, 5, 2, 15, 59, 59) / 1000)
  })

  it('DateTimePicker displays and emits fixed Asia/Shanghai instants', () => {
    const onChange = vi.fn()
    // 2026-06-01 17:05:09 UTC === 2026-06-02 01:05:09 CST
    const initial = new Date(Date.UTC(2026, 5, 1, 17, 5, 9))
    render(<DateTimePicker value={initial} onChange={onChange} />)

    expect(screen.getByText('2026-06-02')).toBeTruthy()
    const timeInput = screen.getByLabelText('Time') as HTMLInputElement
    expect(timeInput.value).toBe('01:05:09')

    fireEvent.change(timeInput, { target: { value: '09:30:00' } })
    expect(onChange).toHaveBeenCalledTimes(1)
    const updated = onChange.mock.calls[0]?.[0] as Date
    // 2026-06-02 09:30:00 CST === 2026-06-02 01:30:00 UTC
    expect(updated.getTime()).toBe(Date.UTC(2026, 5, 2, 1, 30, 0))
  })

  it('resolves the first accessible /site-admin section for scoped sub-admins', () => {
    const reviewOnly = makeAdmin([ADTY_PERMISSIONS.SITE_REVIEW])
    const settingsOnly = makeAdmin([ADTY_PERMISSIONS.SITE_SETTINGS_READ])
    const readAdmin = makeAdmin([ADTY_PERMISSIONS.SITE_READ])
    const noSitePerm = makeAdmin([ADTY_PERMISSIONS.USER_READ])

    expect(getFirstAccessibleSiteAdminSection(reviewOnly)).toBe('reviews')
    expect(getFirstAccessibleSiteAdminSection(settingsOnly)).toBe('domains')
    expect(getFirstAccessibleSiteAdminSection(readAdmin)).toBe('sites')
    expect(getFirstAccessibleSiteAdminSection(noSitePerm)).toBeNull()
  })

  it('hides 2FA disable and backup-code regeneration controls during remediationMode', () => {
    const { rerender } = render(<TwoFACard loading={false} remediationMode />)
    expect(screen.queryByText('Regenerate Backup Codes')).toBeNull()
    expect(screen.queryByText('Disable 2FA')).toBeNull()

    rerender(<TwoFACard loading={false} remediationMode={false} />)
    expect(screen.getByText('Regenerate Backup Codes')).toBeTruthy()
    expect(screen.getByText('Disable 2FA')).toBeTruthy()
  })
})
