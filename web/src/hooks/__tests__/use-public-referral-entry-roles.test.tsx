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
import { afterEach, expect, it, vi } from 'vitest'

import { AffiliateBanner } from '@/features/marketing/home/components/affiliate-banner'
import { ReferralEntryConfirmed } from '@/hooks/use-public-referral-entry'
import { clearAuthentication } from '@/lib/auth-session'
import { ROLE } from '@/lib/roles'
import { type AuthUser, useAuthStore } from '@/stores/auth-store'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

afterEach(() => {
  cleanup()
  clearAuthentication(false)
})

const customer: AuthUser = { id: 5, username: 'customer', role: ROLE.USER }

function bannerLinks() {
  return document.querySelectorAll('a[href="/affiliate"]')
}

function renderBannerFor(user: AuthUser) {
  useAuthStore.getState().auth.setUser(user)
  render(
    <ReferralEntryConfirmed.Provider value>
      <AffiliateBanner open rate={10} />
    </ReferralEntryConfirmed.Provider>
  )
}

it('shows the home promotion banner to a confirmed ordinary customer', () => {
  renderBannerFor(customer)
  expect(bannerLinks()).toHaveLength(1)
})

it.each([
  ['an administrator', { role: ROLE.ADMIN }],
  ['an active site owner', { adty_site_owner: true }],
  ['an archived site owner', { adty_archived_site_owner: true }],
])(
  'hides the home promotion banner from %s, who has no personal referral page',
  (_label, extra) => {
    renderBannerFor({ ...customer, ...extra })
    expect(bannerLinks()).toHaveLength(0)
  }
)
