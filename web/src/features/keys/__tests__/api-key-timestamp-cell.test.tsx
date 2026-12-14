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
import { cleanup, render } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'

import { ApiKeyActivityCell } from '../components/api-key-timestamp-cell'
import type { ApiKey } from '../types'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

describe('API key activity age', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-06-30T16:30:00Z'))
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
  })

  it.each([
    { lastUsed: '2026-03-31T12:00:00.000Z', stale: true },
    { lastUsed: '2026-03-31T16:30:00.000Z', stale: false },
  ])(
    'marks $lastUsed stale only when it is before three Shanghai calendar months ago',
    ({ lastUsed, stale }) => {
      const apiKey: ApiKey = {
        id: 1,
        name: 'production',
        key: 'masked',
        status: 1,
        remain_quota: 0,
        used_quota: 0,
        unlimited_quota: true,
        expired_time: -1,
        created_time: Date.parse('2026-01-01T00:00:00Z') / 1000,
        accessed_time: Date.parse(lastUsed) / 1000,
        group: 'default',
        auto_groups: [],
        cross_group_retry: false,
        model_limits_enabled: false,
        model_limits: '',
        allow_ips: '',
        allow_user_quota_query: false,
      }
      const { container } = render(
        <TooltipProvider>
          <ApiKeyActivityCell apiKey={apiKey} now={Date.now()} />
        </TooltipProvider>
      )

      const timestamp = container.querySelector<HTMLTimeElement>(
        `time[datetime="${lastUsed}"]`
      )
      expect(timestamp).not.toBeNull()
      expect(timestamp?.classList.contains('text-warning')).toBe(stale)
    }
  )
})
