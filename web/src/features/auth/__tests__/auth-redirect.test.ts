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
import { describe, expect, it } from 'vitest'

import { authRedirectSearch, sanitizeAuthRedirect } from '../lib/auth-redirect'

const ORIGIN = 'https://console.example.com'

describe('sanitizeAuthRedirect', () => {
  it('accepts safe relative in-app paths and preserves query/hash', () => {
    expect(sanitizeAuthRedirect('/support#new-ticket', ORIGIN)).toBe(
      '/support#new-ticket'
    )
    expect(sanitizeAuthRedirect('/dashboard', ORIGIN)).toBe('/dashboard')
    expect(sanitizeAuthRedirect('/usage-logs/common?page=2#top', ORIGIN)).toBe(
      '/usage-logs/common?page=2#top'
    )
    expect(
      sanitizeAuthRedirect('https://console.example.com/keys?tab=all', ORIGIN)
    ).toBe('/keys?tab=all')
  })

  it('rejects cross-origin and protocol-relative open redirects', () => {
    expect(sanitizeAuthRedirect('https://evil.com/phish', ORIGIN)).toBeNull()
    expect(sanitizeAuthRedirect('//evil.com/phish', ORIGIN)).toBeNull()
    expect(sanitizeAuthRedirect('javascript:alert(1)', ORIGIN)).toBeNull()
  })

  it('rejects double-slash same-origin bypass such as https://host//evil.com and backslashes', () => {
    expect(
      sanitizeAuthRedirect('https://console.example.com//evil.com', ORIGIN)
    ).toBeNull()
    expect(
      sanitizeAuthRedirect(
        'https://console.example.com///evil.com/path',
        ORIGIN
      )
    ).toBeNull()
    expect(sanitizeAuthRedirect('/\\evil.com', ORIGIN)).toBeNull()
    expect(
      sanitizeAuthRedirect('https://console.example.com/a\\b', ORIGIN)
    ).toBeNull()
  })

  it('rejects auth route redirect loops', () => {
    const loopPaths = [
      '/sign-in',
      '/sign-in?redirect=%2Fdashboard',
      '/sign-up',
      '/sign-up/invite',
      '/register',
      '/register?site_invite=abc',
      '/otp',
      '/forgot-password',
      '/OTP/',
      '/reset',
      '/reset?token=abc',
      '/user/reset',
      '/user/reset/confirm',
      'https://console.example.com/sign-in?next=%2F',
    ]
    for (const path of loopPaths) {
      expect(sanitizeAuthRedirect(path, ORIGIN)).toBeNull()
    }
  })

  it('allows non-auth routes that share a prefix', () => {
    expect(sanitizeAuthRedirect('/sign-in-guide', ORIGIN)).toBe(
      '/sign-in-guide'
    )
    expect(sanitizeAuthRedirect('/reset-guide', ORIGIN)).toBe('/reset-guide')
  })

  it('explicitly clears unsafe redirect in authRedirectSearch so parent search cannot leak through', () => {
    const unsafe = { redirect: 'https://evil.com/phish' }
    const validated = authRedirectSearch(unsafe, ORIGIN)
    expect('redirect' in validated).toBe(true)
    expect(validated.redirect).toBeUndefined()
    // Simulate TanStack Router merging parentSearch + strictSearch
    const merged = { ...unsafe, ...validated }
    expect(merged.redirect).toBeUndefined()

    const loop = { redirect: '/register?site_invite=abc' }
    expect(
      { ...loop, ...authRedirectSearch(loop, ORIGIN) }.redirect
    ).toBeUndefined()

    const safe = { redirect: '/support#new-ticket' }
    expect({ ...safe, ...authRedirectSearch(safe, ORIGIN) }.redirect).toBe(
      '/support#new-ticket'
    )
    // Without window/origin (e.g. SSR), safely clears redirect instead of throwing
    expect(authRedirectSearch(safe).redirect).toBeUndefined()
  })
})
