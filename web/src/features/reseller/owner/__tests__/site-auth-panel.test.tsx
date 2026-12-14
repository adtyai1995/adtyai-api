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
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { SiteAuthPanel } from '../components/site-auth-panel'
import type { OwnerSite, SiteAuthConfigView } from '../types'

const verifyMock = vi.fn()

vi.mock('@/lib/api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/api')>()
  return {
    ...actual,
    api: { ...actual.api, get: vi.fn(), put: vi.fn() },
  }
})

vi.mock('../components/owner-verification-context', () => ({
  useOwnerVerification: () => ({
    verify: verifyMock,
    verifying: false,
  }),
}))

vi.mock('@/hooks/use-draft-navigation', () => ({
  useDraftNavigation: vi.fn(),
}))

vi.mock('@tanstack/react-router', () => ({
  Link: (props: { children?: ReactNode; to?: string }) => (
    <a href={props.to ?? '#'}>{props.children}</a>
  ),
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
  }),
}))

function renderWithQuery(ui: ReactNode) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(<QueryClientProvider client={client}>{ui}</QueryClientProvider>)
}

function makeOwnerSite(): OwnerSite {
  return {
    id: 1,
    status: 'active',
    subdomain: 'shop',
    root_domain: 'example.test',
    host: 'shop.example.test',
    base_url: 'https://shop.example.test',
    cost_factor: '1.0',
    custom_domain_enabled: true,
    sender_domain_enabled: false,
    brand: { name: 'Shop', logo_url: '', notice: '', support_contact: '' },
    bonus_methods: [],
    seo_index: true,
    close_execute_at: 0,
    prices: [],
    pricing_version: 1,
    domains: [],
    visibility: {},
  }
}

function makeAuthConfig(
  overrides: Partial<SiteAuthConfigView> = {}
): SiteAuthConfigView {
  return {
    password_login_enabled: true,
    register_enabled: true,
    password_register_enabled: true,
    email_verification_enabled: false,
    email_domain_restriction_enabled: false,
    email_alias_restriction_enabled: false,
    email_domain_whitelist: ['original.example'],
    mail_configured: true,
    auth_config_revision: 5,
    ...overrides,
  }
}

describe('SiteAuthPanel', () => {
  beforeEach(() => {
    verifyMock.mockResolvedValue('proof-token-123')
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: makeAuthConfig() },
    })
    vi.mocked(api.put).mockResolvedValue({
      data: {
        success: true,
        data: makeAuthConfig({ auth_config_revision: 6 }),
      },
    })
  })

  afterEach(() => {
    cleanup()
    vi.resetAllMocks()
  })

  it('disables enabling email verification and links to mail config when site email is unconfigured', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: { success: true, data: makeAuthConfig({ mail_configured: false }) },
    })

    renderWithQuery(<SiteAuthPanel site={makeOwnerSite()} />)

    await waitFor(() => {
      expect(screen.getByText('Basic Authentication')).toBeTruthy()
    })

    expect(screen.getByText('Email not configured')).toBeTruthy()
    expect(screen.getByText('Go to email configuration')).toBeTruthy()
    expect(screen.queryByRole('switch', { name: 'Password Login' })).toBeNull()

    const emailSwitch = screen.getByRole('switch', {
      name: 'Email Verification',
    })
    expect(emailSwitch.getAttribute('aria-checked')).toBe('false')
    expect(emailSwitch.hasAttribute('data-disabled')).toBe(true)
    fireEvent.click(emailSwitch)
    expect(emailSwitch.getAttribute('aria-checked')).toBe('false')
  })

  it('validates domain whitelist and saves with step-up proof when mail is configured', async () => {
    vi.mocked(api.get).mockResolvedValue({
      data: {
        success: true,
        data: makeAuthConfig({ email_domain_whitelist: [] }),
      },
    })
    vi.mocked(api.put).mockResolvedValue({
      data: {
        success: true,
        data: makeAuthConfig({
          email_verification_enabled: true,
          email_domain_restriction_enabled: true,
          email_alias_restriction_enabled: true,
          email_domain_whitelist: ['example.com', 'company.com'],
          auth_config_revision: 6,
        }),
      },
    })

    renderWithQuery(<SiteAuthPanel site={makeOwnerSite()} />)

    await waitFor(() => {
      expect(screen.getByText('Email configured')).toBeTruthy()
    })

    fireEvent.click(screen.getByRole('switch', { name: 'Email Verification' }))
    fireEvent.click(
      screen.getByRole('switch', { name: 'Email Domain Restriction' })
    )
    fireEvent.click(
      screen.getByRole('switch', { name: 'Email Alias Restriction' })
    )

    // Empty whitelist blocks submit with inline error.
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))
    expect(
      screen.getByText(
        'Cannot enable the email domain restriction. Enter the allowed email domains first.'
      )
    ).toBeTruthy()
    expect(api.put).not.toHaveBeenCalled()

    // Enter domains and submit.
    fireEvent.change(screen.getByLabelText('Email Domain Whitelist'), {
      target: { value: 'Example.com\ncompany.com\nexample.com' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(verifyMock).toHaveBeenCalledWith('auth.config', 1)
      expect(api.put).toHaveBeenCalledWith(
        '/api/adty/site/auth-config',
        {
          expected_revision: 5,
          email_verification_enabled: true,
          email_domain_restriction_enabled: true,
          email_alias_restriction_enabled: true,
          email_domain_whitelist: ['example.com', 'company.com'],
        },
        {
          headers: { 'X-Security-Proof': 'proof-token-123' },
          singleUseAuthorization: true,
        }
      )
    })
  })

  it('sends only the edited field and baseline revision when saving one setting', async () => {
    renderWithQuery(<SiteAuthPanel site={makeOwnerSite()} />)

    const aliasSwitch = await screen.findByRole('switch', {
      name: 'Email Alias Restriction',
    })
    fireEvent.click(aliasSwitch)
    fireEvent.change(screen.getByLabelText('Email Domain Whitelist'), {
      target: { value: ' Original.Example, original.example\n' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(api.put).toHaveBeenCalledWith(
        '/api/adty/site/auth-config',
        { expected_revision: 5, email_alias_restriction_enabled: true },
        {
          headers: { 'X-Security-Proof': 'proof-token-123' },
          singleUseAuthorization: true,
        }
      )
    })
  })

  it('uses the complete successful response as the next draft and revision baseline', async () => {
    vi.mocked(api.put).mockResolvedValueOnce({
      data: {
        success: true,
        data: makeAuthConfig({
          register_enabled: false,
          password_register_enabled: false,
          email_alias_restriction_enabled: true,
          email_domain_whitelist: ['saved.example'],
          auth_config_revision: 6,
        }),
      },
    })
    renderWithQuery(<SiteAuthPanel site={makeOwnerSite()} />)

    fireEvent.click(
      await screen.findByRole('switch', { name: 'Email Alias Restriction' })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(
        screen
          .getByRole('switch', { name: 'Registration Enabled' })
          .getAttribute('aria-checked')
      ).toBe('false')
      expect(
        screen
          .getByRole('switch', { name: 'Password Registration' })
          .getAttribute('aria-checked')
      ).toBe('false')
      expect(
        screen.getByLabelText<HTMLTextAreaElement>('Email Domain Whitelist')
          .value
      ).toBe('saved.example')
      expect(
        screen.getByRole('button', { name: 'Save' }).hasAttribute('disabled')
      ).toBe(true)
    })

    fireEvent.click(
      screen.getByRole('switch', { name: 'Email Alias Restriction' })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(api.put).toHaveBeenNthCalledWith(
        2,
        '/api/adty/site/auth-config',
        { expected_revision: 6, email_alias_restriction_enabled: false },
        {
          headers: { 'X-Security-Proof': 'proof-token-123' },
          singleUseAuthorization: true,
        }
      )
    })
  })

  it('keeps local edits on conflict, adopts untouched current fields, and saves only actual differences after explicit confirmation', async () => {
    vi.mocked(api.put).mockRejectedValueOnce({
      isAxiosError: true,
      response: {
        status: 409,
        data: {
          success: false,
          code: 'AUTH_CONFIG_CONFLICT',
          data: {
            current: makeAuthConfig({
              register_enabled: false,
              password_register_enabled: false,
              email_verification_enabled: true,
              email_domain_restriction_enabled: true,
              email_domain_whitelist: ['remote.example'],
              auth_config_revision: 6,
            }),
          },
        },
      },
    })
    renderWithQuery(<SiteAuthPanel site={makeOwnerSite()} />)

    fireEvent.click(
      await screen.findByRole('switch', { name: 'Email Alias Restriction' })
    )
    fireEvent.change(screen.getByLabelText('Email Domain Whitelist'), {
      target: { value: 'Local.Example, local.example' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await screen.findByText('These settings have changed')
    expect(api.put).toHaveBeenCalledTimes(1)
    expect(verifyMock).toHaveBeenCalledTimes(1)
    expect(
      screen
        .getByRole('switch', { name: 'Email Alias Restriction' })
        .getAttribute('aria-checked')
    ).toBe('true')
    expect(
      screen.getByLabelText<HTMLTextAreaElement>('Email Domain Whitelist').value
    ).toBe('Local.Example, local.example')
    expect(
      screen
        .getByRole('switch', { name: 'Registration Enabled' })
        .getAttribute('aria-checked')
    ).toBe('false')
    expect(
      screen
        .getByRole('switch', { name: 'Password Registration' })
        .getAttribute('aria-checked')
    ).toBe('false')
    expect(
      screen
        .getByRole('switch', { name: 'Email Verification' })
        .getAttribute('aria-checked')
    ).toBe('true')
    expect(
      screen
        .getByRole('switch', { name: 'Email Domain Restriction' })
        .getAttribute('aria-checked')
    ).toBe('true')

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(verifyMock).toHaveBeenNthCalledWith(2, 'auth.config', 1)
      expect(api.put).toHaveBeenNthCalledWith(
        2,
        '/api/adty/site/auth-config',
        {
          expected_revision: 6,
          email_alias_restriction_enabled: true,
          email_domain_whitelist: ['local.example'],
        },
        {
          headers: { 'X-Security-Proof': 'proof-token-123' },
          singleUseAuthorization: true,
        }
      )
    })
  })

  it('keeps the unsaved draft when step-up verification is cancelled', async () => {
    verifyMock.mockResolvedValueOnce(null)
    renderWithQuery(<SiteAuthPanel site={makeOwnerSite()} />)

    fireEvent.click(
      await screen.findByRole('switch', { name: 'Registration Enabled' })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(verifyMock).toHaveBeenCalledWith('auth.config', 1)
      expect(
        screen.getByRole('button', { name: 'Save' }).hasAttribute('disabled')
      ).toBe(false)
    })
    expect(api.put).not.toHaveBeenCalled()
    expect(
      screen
        .getByRole('switch', { name: 'Registration Enabled' })
        .getAttribute('aria-checked')
    ).toBe('false')

    fireEvent.click(screen.getByRole('button', { name: 'Save' }))

    await waitFor(() => {
      expect(api.put).toHaveBeenCalledWith(
        '/api/adty/site/auth-config',
        { expected_revision: 5, register_enabled: false },
        {
          headers: { 'X-Security-Proof': 'proof-token-123' },
          singleUseAuthorization: true,
        }
      )
    })
  })
})
