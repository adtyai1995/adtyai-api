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
import userEvent from '@testing-library/user-event'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { RequestSimulation } from '../request-simulation'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

async function openFixedTimeSimulation() {
  const user = userEvent.setup()
  render(
    <RequestSimulation
      expression='hour() == 0 ? tier("shanghai-midnight", 1) : tier("other-hour", 2)'
      mode='task'
    />
  )
  await user.click(screen.getByRole('button', { name: 'Request simulation' }))
  await user.click(screen.getByRole('combobox', { name: 'Simulation time' }))
  await user.click(
    await screen.findByRole('option', { name: 'Specified time' })
  )
  return screen.getByRole('textbox', {
    name: 'Specified time',
  }) as HTMLInputElement
}

describe('request simulation time', () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-31T16:30:00Z'))
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: () => false,
    }))
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      }
    )
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('opens the specified-time field with the current Shanghai date and offset', async () => {
    const input = await openFixedTimeSimulation()

    expect(input.value).toBe('2027-01-01T00:30:00.000+08:00')
  })

  it('keeps an explicitly entered Z instant unchanged when selecting the Shanghai pricing tier', async () => {
    const input = await openFixedTimeSimulation()
    fireEvent.change(input, { target: { value: '2026-06-01T16:30:00Z' } })

    expect(screen.getByRole('status').textContent).toContain(
      'Hit tier: shanghai-midnight'
    )
  })
})
