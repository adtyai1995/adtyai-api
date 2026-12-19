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
import { renderHook } from '@testing-library/react'
import { describe, expect, it, vi } from 'vitest'

import { formatUsd, formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { useAuthRedirect } from '../hooks/use-auth-redirect'

const navigateMock = vi.fn()

vi.mock('@tanstack/react-router', () => ({
  useNavigate: () => navigateMock,
}))

describe('Mode F R28 Batch 3C regressions', () => {
  it('redirects restricted login sessions (must_change_password or twofa_rebind_required) directly to /security', async () => {
    navigateMock.mockReset()
    useAuthStore.setState((state) => ({
      auth: {
        ...state.auth,
        session: { sid: 'sess-1', expires_at: 9999999999 } as never,
      },
    }))

    const { result } = renderHook(() => useAuthRedirect())
    await result.current.handleLoginSuccess(
      {
        access_token: 'tok-1',
        token_type: 'Bearer',
        access_expires_at: 9999999999,
        session: { sid: 'sess-1', expires_at: 9999999999 } as never,
        user: {
          id: 101,
          username: 'restricted_user',
          role: ROLE.USER,
          must_change_password: true,
        } as never,
      },
      '/dashboard'
    )

    expect(navigateMock).toHaveBeenCalledWith({
      to: '/security',
      replace: true,
    })
  })

  it('formats USD as $10.00 and USDT with 2+ decimals and USDT suffix', () => {
    expect(formatUsd(Number('10'), 'en-US')).toBe('$10.00')
    const usdtWhole = parseUsdUnits('10', { overflow: 'truncate' })
    expect(
      `${formatUsdUnits(usdtWhole ?? 0n, { minFractionDigits: 2 })} USDT`
    ).toBe('10.00 USDT')
    const usdtPrecise = parseUsdUnits('20.0045', { overflow: 'truncate' })
    expect(
      `${formatUsdUnits(usdtPrecise ?? 0n, { minFractionDigits: 2 })} USDT`
    ).toBe('20.0045 USDT')
  })

  it('accepts unmodified 8-decimal legacy network fee while rejecting 7-decimal newly edited fee', () => {
    expect(parseUsdUnits('0.12345678', { maxDecimals: 8 })).toBe(12345678n)
    expect(parseUsdUnits('0.1234567', { maxDecimals: 6 })).toBeNull()
    expect(parseUsdUnits('0.123456', { maxDecimals: 6 })).toBe(12345600n)
  })
})
