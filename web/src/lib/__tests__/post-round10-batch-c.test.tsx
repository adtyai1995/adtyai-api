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
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  buildSiteCloseAckKey,
  formatClosingCountdown,
} from '@/components/layout/lib/site-closing-notice-utils'
import { exportAllTickets } from '@/features/tickets/ticket-center-api'
import { api } from '@/lib/api'

const identityT = (key: string, opts?: Record<string, unknown>) => {
  if (!opts) return key
  return Object.entries(opts).reduce(
    (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
    key
  )
}

describe('Post-Round 10 Batch C regressions', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('formats site-closing countdown and generates revision-scoped acknowledgement keys', () => {
    const nowMs = 1_700_000_000_000
    const nowSec = nowMs / 1000
    expect(
      formatClosingCountdown(nowSec + 2 * 86400 + 5 * 3600, nowMs, identityT)
    ).toBe('2d 5h')
    expect(
      formatClosingCountdown(nowSec + 3 * 3600 + 25 * 60, nowMs, identityT)
    ).toBe('3h 25m')
    expect(formatClosingCountdown(nowSec + 30, nowMs, identityT)).toBe(
      'Less than 1 minute'
    )

    const k1 = buildSiteCloseAckKey(10, 1, 99)
    const k2 = buildSiteCloseAckKey(10, 2, 99)
    expect(k1).not.toBe(k2)
  })

  it('exportAllTickets maps internal related_group to localized display name for non-platform scopes', async () => {
    let blobTextPromise: Promise<string> | undefined
    vi.spyOn(URL, 'createObjectURL').mockImplementation((obj) => {
      if (obj instanceof Blob) {
        blobTextPromise = obj.text()
      }
      return 'blob:test'
    })
    vi.spyOn(URL, 'revokeObjectURL').mockImplementation(() => {})
    const clickSpy = vi.fn()
    vi.stubGlobal('document', {
      createElement: () => ({
        href: '',
        download: '',
        click: clickSpy,
      }),
    })

    vi.spyOn(api, 'get').mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          tickets: [
            {
              id: 1,
              related_group: 'g9k2a',
            },
          ],
        },
      },
    })

    await exportAllTickets(
      { scope: 'owner', page: 1, page_size: 20 } as never,
      identityT as never,
      (id) => (id === 'g9k2a' ? 'Pro Plan' : id)
    )
    const capturedJson = (await blobTextPromise) ?? ''
    expect(clickSpy).toHaveBeenCalledTimes(1)
    expect(capturedJson).toContain('"related_group": "Pro Plan"')
    expect(capturedJson).not.toContain('g9k2a')
  })
})
