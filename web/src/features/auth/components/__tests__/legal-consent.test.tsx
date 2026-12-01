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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { cleanup, render, renderHook, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { HtmlContent } from '@/components/html-content'
import { useFAQ } from '@/features/dashboard/hooks/use-status-data'
import { adtySiteQueryKey } from '@/lib/adty-site'

import { LegalConsent } from '../legal-consent'
import { TermsFooter } from '../terms-footer'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({
    loading: false,
    status: {
      faq: [
        { question: 'How do I pay?', answer: 'Open your wallet.' },
        { question: '如何退款？', answer: '旧政策' },
        { question: 'Payment support', answer: '[Policy](/refund-policy)' },
      ],
    },
  }),
}))

afterEach(cleanup)

it('keeps ordinary FAQ entries and custom footer links alongside retired content', () => {
  const { result } = renderHook(useFAQ)
  expect(result.current.items.map((item) => item.question)).toEqual([
    'How do I pay?',
  ])
  const { container } = render(
    <HtmlContent
      variant='footer'
      content={
        '<div><a href="/privacy-policy">Privacy</a><a href="/refund-policy">Policy</a>' +
        '<a href="/old">Re<strong>fund</strong></a><p>如何退款？</p><span>Support</span></div>'
      }
    />
  )
  expect(
    screen.getAllByRole('link').map((link) => link.getAttribute('href'))
  ).toEqual(['/privacy-policy'])
  expect(container.textContent).toBe('PrivacySupport')
})

describe('registration legal links', () => {
  it.each(['checkbox', 'footer'])(
    'shows only the two current policies in the %s even with cached legacy settings',
    (location) => {
      const client = new QueryClient()
      client.setQueryData(adtySiteQueryKey, { refund_policy_enabled: true })
      const status = {
        user_agreement_enabled: true,
        privacy_policy_enabled: true,
      }

      render(
        <QueryClientProvider client={client}>
          {location === 'checkbox' ? (
            <LegalConsent
              status={status}
              checked={false}
              onCheckedChange={() => {}}
            />
          ) : (
            <TermsFooter status={status} variant='sign-up' />
          )}
        </QueryClientProvider>
      )

      expect(
        screen.getAllByRole('link').map((link) => link.getAttribute('href'))
      ).toEqual(['/user-agreement', '/privacy-policy'])
    }
  )
})
