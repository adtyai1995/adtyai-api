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
import { cleanup, render, screen, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { Footer } from '../components/footer'

const { mockStatusRef, mockSystemConfigRef } = vi.hoisted(() => ({
  mockStatusRef: {
    current: {
      adty_site: undefined as { id: number; name: string } | undefined,
      user_agreement_enabled: false,
      privacy_policy_enabled: false,
    },
  },
  mockSystemConfigRef: {
    current: {
      systemName: 'ADTY AI',
      logo: '',
      footerHtml: '',
      demoSiteEnabled: false,
    },
  },
}))

vi.mock('@tanstack/react-router', () => ({
  Link: (props: { to: string; children: ReactNode; className?: string }) => (
    <a href={props.to} className={props.className}>
      {props.children}
    </a>
  ),
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: mockStatusRef.current }),
}))

vi.mock('@/hooks/use-system-config', () => ({
  useSystemConfig: () => mockSystemConfigRef.current,
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

describe('public Footer', () => {
  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    mockStatusRef.current = {
      adty_site: undefined,
      user_agreement_enabled: false,
      privacy_policy_enabled: false,
    }
    mockSystemConfigRef.current = {
      systemName: 'ADTY AI',
      logo: '',
      footerHtml: '',
      demoSiteEnabled: false,
    }
  })

  it('shows the Shanghai copyright year while other regions are still in the previous year', () => {
    vi.useFakeTimers({ toFake: ['Date'] })
    vi.setSystemTime(new Date('2026-12-31T16:30:00Z'))

    render(<Footer />)

    expect(screen.getByText(/^© 2027 ADTY AI\./)).not.toBeNull()
  })

  it.each(['main site', 'white-label subsite'])(
    'shows only the configured site links on the %s',
    (site) => {
      if (site === 'white-label subsite') {
        mockStatusRef.current.adty_site = { id: 9, name: 'Nova AI' }
        mockSystemConfigRef.current.systemName = 'Nova AI'
      }
      render(<Footer />)
      const footer = within(screen.getByRole('contentinfo'))
      expect(footer.queryByRole('navigation', { name: 'Legal' })).toBeNull()
      expect(footer.queryByText(/contributors/i)).toBeNull()
      expect(footer.queryByRole('button')).toBeNull()
      expect(
        footer.getAllByRole('link').map((link) => link.getAttribute('href'))
      ).toEqual(
        site === 'main site'
          ? ['/', '/partner', 'https://github.com/adtyai1995/adtyai-api']
          : ['/']
      )
    }
  )

  it('links to the site policies when enabled', () => {
    mockStatusRef.current.user_agreement_enabled = true
    mockStatusRef.current.privacy_policy_enabled = true
    render(<Footer />)

    const legal = within(screen.getByRole('navigation', { name: 'Legal' }))
    expect(
      legal.getAllByRole('link').map((link) => link.getAttribute('href'))
    ).toEqual(['/user-agreement', '/privacy-policy'])
  })
})
