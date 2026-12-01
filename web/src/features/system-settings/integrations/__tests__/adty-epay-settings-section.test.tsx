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

import {
  AdtyEpaySettingsSection,
  type AdtyEpaySettingsDefaults,
} from '../adty-epay-settings-section'

vi.mock('../../hooks/use-update-option', () => ({
  useBatchUpdateOptions: () => ({
    updateBatch: vi.fn(),
    isPending: false,
  }),
}))

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn() },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (!params) return key
      return Object.entries(params).reduce(
        (acc, [k, v]) => acc.replaceAll(`{{${k}}}`, String(v)),
        key
      )
    },
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

const DEFAULTS: AdtyEpaySettingsDefaults = {
  orderMinutes: 10,
  channelTimeoutSeconds: 5,
  totalTimeoutSeconds: 12,
  queryAfterSeconds: 120,
  expiredQuerySeconds: 0,
  unpaidThreshold: 0,
  probeEnabled: false,
  probeIntervalMinutes: 5,
}

describe('AdtyEpaySettingsSection parameter range alignment', () => {
  afterEach(() => {
    cleanup()
  })

  it('enforces exact backend inclusive bounds for all five epay parameters', () => {
    render(<AdtyEpaySettingsSection defaultValues={DEFAULTS} inlineActions />)

    const cases = [
      {
        label: 'Order validity (minutes)',
        valid: ['1', '120'],
        invalid: ['0', '121'],
      },
      {
        label: 'Query unpaid orders after (seconds)',
        valid: ['10', '86400'],
        invalid: ['9', '86401'],
      },
      {
        label: 'Keep querying expired orders for (seconds)',
        valid: ['0', '604800'],
        invalid: ['604801'],
      },
      {
        label: 'Unpaid orders in a row before maintenance',
        valid: ['0', '1000'],
        invalid: ['1001'],
      },
      {
        label: 'Probe interval (minutes)',
        valid: ['1', '1440'],
        invalid: ['0', '1441'],
      },
    ]

    for (const item of cases) {
      const input = screen.getByLabelText(item.label)
      for (const bad of item.invalid) {
        fireEvent.change(input, { target: { value: bad } })
        expect(input.getAttribute('aria-invalid')).toBe('true')
      }
      for (const good of item.valid) {
        fireEvent.change(input, { target: { value: good } })
        expect(input.getAttribute('aria-invalid')).toBe('false')
      }
    }
  })
})
