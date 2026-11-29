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

import { Calendar } from '../calendar'
import {
  Command,
  CommandEmpty,
  CommandGroup,
  CommandInput,
  CommandItem,
  CommandList,
} from '../command'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

afterEach(() => {
  cleanup()
})

describe('Zero-dep Command & dayjs Calendar primitives', () => {
  it('filters items and supports keyboard selection in Command', () => {
    const onSelect = vi.fn()
    render(
      <Command>
        <CommandInput placeholder='Search provider...' />
        <CommandList>
          <CommandEmpty>Nothing found</CommandEmpty>
          <CommandGroup heading='Providers'>
            <CommandItem value='OpenAI' onSelect={onSelect}>
              OpenAI
            </CommandItem>
            <CommandItem value='Anthropic' onSelect={onSelect}>
              Anthropic
            </CommandItem>
          </CommandGroup>
        </CommandList>
      </Command>
    )

    const input = screen.getByPlaceholderText('Search provider...')
    fireEvent.change(input, { target: { value: 'anth' } })
    expect(screen.queryByText('OpenAI')).toBeNull()
    expect(screen.getByText('Anthropic')).toBeTruthy()

    fireEvent.keyDown(input, { key: 'Enter' })
    expect(onSelect).toHaveBeenCalledWith('Anthropic')

    fireEvent.change(input, { target: { value: 'zzzzzz' } })
    expect(screen.getByText('Nothing found')).toBeTruthy()
  })

  it('navigates months and selects a date in Calendar', () => {
    const onSelect = vi.fn()
    const initial = new Date(2026, 4, 15) // May 15, 2026
    render(<Calendar selected={initial} onSelect={onSelect} />)

    fireEvent.click(screen.getByRole('button', { name: 'Next month' }))
    const dayTen = screen
      .getAllByRole('button')
      .find((btn) => btn.textContent === '10' && !btn.hasAttribute('disabled'))
    expect(dayTen).toBeTruthy()
    if (dayTen) fireEvent.click(dayTen)

    expect(onSelect).toHaveBeenCalledTimes(1)
    const picked = onSelect.mock.calls[0]?.[0] as Date | undefined
    expect(picked?.getFullYear()).toBe(2026)
    expect(picked?.getMonth()).toBe(5) // June
    expect(picked?.getDate()).toBe(10)
  })
})
