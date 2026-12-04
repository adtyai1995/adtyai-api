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
import {
  act,
  cleanup,
  render,
  renderHook,
  screen,
} from '@testing-library/react'
import i18next from 'i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import {
  parseSavedIntent,
  useWithdrawalIntent,
} from '../shared/use-withdrawal-intent'

function IntentProbe() {
  const { saved } = useWithdrawalIntent('/api/site/withdrawals', 42)
  return <div data-testid='saved'>{saved ? saved.key : 'none'}</div>
}

describe('parseSavedIntent & useWithdrawalIntent corrupt storage handling', () => {
  beforeEach(() => {
    localStorage.clear()
    useAuthStore.setState({
      auth: {
        ...useAuthStore.getState().auth,
        user: { id: 7 } as never,
      },
    })
  })

  afterEach(() => {
    cleanup()
    localStorage.clear()
    vi.restoreAllMocks()
  })

  it('validates saved intent JSON structure safely', () => {
    expect(parseSavedIntent(null)).toBeNull()
    expect(parseSavedIntent('{bad json')).toBeNull()
    expect(parseSavedIntent('[]')).toBeNull()
    expect(parseSavedIntent('"str"')).toBeNull()
    expect(
      parseSavedIntent(
        JSON.stringify({ key: 123, amount: '10', method: 'usdt' })
      )
    ).toBeNull()
    expect(
      parseSavedIntent(
        JSON.stringify({ key: '', amount: '10', method: 'usdt' })
      )
    ).toBeNull()
    expect(
      parseSavedIntent(
        JSON.stringify({ key: 'abc', amount: 10, method: 'usdt' })
      )
    ).toBeNull()
    expect(
      parseSavedIntent(
        JSON.stringify({
          key: 'abc123',
          amount: '25.00',
          method: 'usdt',
          accepted: true,
          receipt: 99,
        })
      )
    ).toEqual({
      key: 'abc123',
      amount: '25.00',
      method: 'usdt',
      accepted: true,
      receipt: 99,
    })
  })

  it('clears malformed localStorage entries without crashing', () => {
    const slot = 'adty-withdrawal:7:42:/api/site/withdrawals'
    localStorage.setItem(slot, '{corrupt')

    render(<IntentProbe />)

    expect(screen.getByTestId('saved').textContent).toBe('none')
    expect(localStorage.getItem(slot)).toBeNull()
  })

  it('preserves a previously submitted key while browser storage is unreadable', async () => {
    await i18next.init({ lng: 'en', resources: { en: { translation: {} } } })
    const path = '/api/user/referral/withdrawals'
    const slot = `adty-withdrawal:7:0:${path}`
    const draft = { amount: '20', method: 'usdt' }
    localStorage.setItem(slot, JSON.stringify({ ...draft, key: 'original' }))
    const read = vi
      .spyOn(Storage.prototype, 'getItem')
      .mockImplementation(() => {
        throw new DOMException('Storage blocked', 'SecurityError')
      })
    const lookup = vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: { id: 71 } },
    })
    const { result } = renderHook(() => useWithdrawalIntent(path, 0))
    await expect(result.current.prepare(draft)).rejects.toThrow(
      'Cannot check previous withdrawals. Allow storage in this browser and retry without clearing site data.'
    )
    expect(lookup).not.toHaveBeenCalled()
    read.mockRestore()
    await act(async () => {
      expect(await result.current.prepare(draft)).toBeNull()
    })
    expect(lookup).toHaveBeenCalledWith(
      `${path}/by-key`,
      expect.objectContaining({ headers: { 'Idempotency-Key': 'original' } })
    )
    expect(result.current.saved?.receipt).toBe(71)
  })
})
