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
import { act, renderHook, waitFor } from '@testing-library/react'
import { beforeEach, describe, expect, it, vi } from 'vitest'

import { useSecureVerification } from '../hooks/use-secure-verification'

const { checkVerificationMethodsMock, verifyMock } = vi.hoisted(() => ({
  checkVerificationMethodsMock: vi.fn(),
  verifyMock: vi.fn(),
}))

vi.mock('../api', () => ({
  checkVerificationMethods: (...args: unknown[]) =>
    checkVerificationMethodsMock(...args),
  getLoginVerificationRequirements: vi.fn(),
  verify: (...args: unknown[]) => verifyMock(...args),
  verifyLogin: vi.fn(),
}))

describe('useSecureVerification (P1 root_exempt removal)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('never auto-bypasses verification when an unknown root_exempt method is returned', async () => {
    checkVerificationMethodsMock.mockResolvedValueOnce({
      methods: [
        { method: 'root_exempt', available: true },
        { method: 'password', available: true },
      ],
      password_encryption_enabled: false,
    })

    const { result } = renderHook(() => useSecureVerification())

    act(() => {
      void result.current.requestVerification({
        scope: 'adty.admin.site_margin',
        context: {
          site_id: 1,
          amount_usd: '10',
          reason: 'audit',
          idempotency_key: 'k-1',
        },
      })
    })

    await waitFor(() => {
      expect(result.current.dialogProps.state.phase).toBe('ready')
    })

    expect(verifyMock).not.toHaveBeenCalled()
    if (result.current.dialogProps.state.phase === 'ready') {
      expect(result.current.dialogProps.state.input).toEqual({
        method: 'password',
        password: '',
      })
    }
  })
})
