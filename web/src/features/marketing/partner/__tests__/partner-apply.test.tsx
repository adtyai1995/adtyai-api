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
  within,
} from '@testing-library/react'
import type { ReactNode } from 'react'
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { PartnerProgram } from '..'
import {
  getPartnerPublicConfig,
  recordPartnerClick,
  sendPartnerEmailCode,
  submitPartnerLead,
  type PartnerPublicConfig,
} from '../api'

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    getPartnerPublicConfig: vi.fn(),
    recordPartnerClick: vi.fn(),
    sendPartnerEmailCode: vi.fn(),
    submitPartnerLead: vi.fn(),
  }
})

vi.mock('@/components/layout', () => ({
  PublicLayout: (props: { children: ReactNode }) => (
    <main>{props.children}</main>
  ),
}))

vi.mock('@/hooks/use-status', () => ({
  useStatus: () => ({ status: null }),
}))

vi.mock('sonner', () => ({
  toast: {
    success: vi.fn(),
    error: vi.fn(),
  },
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params
        ? key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
            String(params[name])
          )
        : key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

function makePublicConfig(
  overrides: Partial<PartnerPublicConfig> = {}
): PartnerPublicConfig {
  return {
    enabled: true,
    default_rate_percent: 5,
    freeze_days: 7,
    root_domain: 'adty.test',
    email_verification_enabled: false,
    turnstile_check: false,
    turnstile_site_key: '',
    has_ref_cookie: false,
    tiers: [
      {
        code: 'diamond',
        name: 'Diamond',
        min_principal_usd: '0',
        deposit_usd: '0',
        cost_factor: '0.95',
        partner_referral_rate: '5',
        sort_order: 1,
      },
      {
        code: 'blackgold',
        name: 'Black Gold',
        min_principal_usd: '5000',
        deposit_usd: '500',
        cost_factor: '0.88',
        partner_referral_rate: '8',
        sort_order: 2,
      },
    ],
    ...overrides,
  }
}

function renderPartnerProgram() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
      mutations: { retry: false },
    },
  })
  return render(
    <QueryClientProvider client={queryClient}>
      <PartnerProgram />
    </QueryClientProvider>
  )
}

function fillValidBaseForm(options?: {
  username?: string
  password?: string
  confirmPassword?: string
  email?: string
  subdomain?: string
  contactName?: string
  contactValue?: string
}) {
  fireEvent.change(screen.getByLabelText(/Owner Login Username/), {
    target: { value: options?.username ?? 'studio_owner' },
  })
  fireEvent.change(screen.getByLabelText(/Login Password/), {
    target: { value: options?.password ?? 'StrongPass123!' },
  })
  fireEvent.change(screen.getByLabelText(/Confirm password/), {
    target: { value: options?.confirmPassword ?? 'StrongPass123!' },
  })
  fireEvent.change(screen.getByLabelText(/Owner Email/), {
    target: { value: options?.email ?? 'owner@studio.test' },
  })
  fireEvent.change(screen.getByLabelText(/Desired Subdomain/), {
    target: { value: options?.subdomain ?? 'StudioOne' },
  })
  fireEvent.change(screen.getByLabelText(/Contact Name/), {
    target: { value: options?.contactName ?? 'Studio Team' },
  })
  fireEvent.change(screen.getByLabelText(/Contact Handle \/ Address/), {
    target: { value: options?.contactValue ?? '@studio_team' },
  })
}

describe('PartnerProgram application flow', () => {
  beforeEach(() => {
    Object.defineProperty(window, 'matchMedia', {
      writable: true,
      configurable: true,
      value: vi.fn().mockImplementation((query: string) => ({
        matches: false,
        media: query,
        onchange: null,
        addListener: vi.fn(),
        removeListener: vi.fn(),
        addEventListener: vi.fn(),
        removeEventListener: vi.fn(),
        dispatchEvent: vi.fn(),
      })),
    })
    window.history.replaceState({}, '', '/partner')
    vi.mocked(recordPartnerClick).mockResolvedValue(undefined)
    vi.mocked(sendPartnerEmailCode).mockResolvedValue(undefined)
    vi.mocked(submitPartnerLead).mockResolvedValue({
      id: 42,
      contact_telegram: '@official_partner_ops',
    })
  })

  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it('shows tier requirements and supply discounts without commission policy', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(makePublicConfig())

    renderPartnerProgram()

    const tiersTable = await screen.findByRole('table', {
      name: 'Site levels',
    })
    const rows = within(tiersTable).getAllByRole('row')
    expect(rows).toHaveLength(3)

    const diamondRow = within(rows[1])
    expect(diamondRow.getByText('Diamond')).toBeTruthy()
    expect(
      diamondRow.getByText('Default starter tier (instant on open)')
    ).toBeTruthy()
    expect(diamondRow.getByText('$0.00')).toBeTruthy()
    expect(diamondRow.getByText('0.95')).toBeTruthy()
    expect(within(tiersTable).getAllByRole('columnheader')).toHaveLength(4)

    const blackGoldRow = within(rows[2])
    expect(blackGoldRow.getByText('Black Gold')).toBeTruthy()
    expect(blackGoldRow.getByText('$5,000.00')).toBeTruthy()
    expect(blackGoldRow.getByText('$500.00')).toBeTruthy()
    expect(blackGoldRow.getByText('0.88')).toBeTruthy()
  })

  it('hides email verification when disabled, submits valid form, and displays the application reference card', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(
      makePublicConfig({ email_verification_enabled: false })
    )

    renderPartnerProgram()

    await screen.findByText('Apply to Become a Partner')

    expect(screen.queryByLabelText(/Referral Code/)).toBeNull()
    expect(screen.queryByLabelText(/Email Verification Code/)).toBeNull()
    expect(screen.queryByRole('button', { name: 'Send code' })).toBeNull()

    const username = '𠮷'.repeat(20)
    expect(
      screen.getByLabelText(/Owner Login Username/).hasAttribute('maxlength')
    ).toBe(false)
    fillValidBaseForm({ username })
    fireEvent.click(
      screen.getByRole('button', { name: 'Submit Partner Application' })
    )

    await waitFor(() => {
      expect(submitPartnerLead).toHaveBeenCalledTimes(1)
    })
    expect(submitPartnerLead).toHaveBeenCalledWith(
      expect.objectContaining({
        owner_username: username,
        owner_password: 'StrongPass123!',
        owner_email: 'owner@studio.test',
        verification_code: undefined,
        desired_subdomain: 'studioone',
        contact_name: 'Studio Team',
        contact_channel: 'telegram',
        contact_value: '@studio_team',
      }),
      undefined
    )

    expect(
      await screen.findByText('Partner Application Submitted')
    ).toBeTruthy()
    expect(screen.getByText('Application Reference: #42')).toBeTruthy()
    expect(
      screen.getByText(
        'Your reseller site application (#42) has been submitted and is pending administrator review. The review result will be sent to owner@studio.test.'
      )
    ).toBeTruthy()
    expect(screen.getByText('@official_partner_ops')).toBeTruthy()
  })

  it('rejects owner usernames outside the code point limits or containing control characters', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(makePublicConfig())
    renderPartnerProgram()
    const input = await screen.findByLabelText(/Owner Login Username/)
    for (const username of ['𠮷𠮷', '𠮷'.repeat(21), 'a\u0081b', 'a@b']) {
      fireEvent.change(input, { target: { value: username } })
      expect(input.getAttribute('aria-invalid')).toBe('true')
    }
  })

  it('shows email verification input and send code button when email verification is enabled', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(
      makePublicConfig({ email_verification_enabled: true })
    )

    renderPartnerProgram()

    await screen.findByText('Apply to Become a Partner')

    const codeInput = screen.getByLabelText(/Email Verification Code/)
    const sendCodeButton = screen.getByRole('button', { name: 'Send code' })
    expect(codeInput).toBeTruthy()
    expect((sendCodeButton as HTMLButtonElement).disabled).toBe(true)

    fireEvent.change(screen.getByLabelText(/Owner Email/), {
      target: { value: 'verified@studio.test' },
    })
    expect((sendCodeButton as HTMLButtonElement).disabled).toBe(false)

    fireEvent.click(sendCodeButton)

    await waitFor(() => {
      expect(sendPartnerEmailCode).toHaveBeenCalledWith(
        'verified@studio.test',
        undefined
      )
    })
  })

  it('blocks submission when the desired subdomain is invalid', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(
      makePublicConfig({ email_verification_enabled: false })
    )

    renderPartnerProgram()
    await screen.findByText('Apply to Become a Partner')

    fillValidBaseForm({ subdomain: '-bad-sub-' })

    const subdomainInput = screen.getByLabelText(/Desired Subdomain/)
    expect(subdomainInput.getAttribute('aria-invalid')).toBe('true')
    expect(screen.getByRole('alert').textContent).toBe(
      'Subdomain may only contain lowercase letters, digits, and hyphens, and cannot start or end with a hyphen'
    )

    fireEvent.click(
      screen.getByRole('button', { name: 'Submit Partner Application' })
    )

    expect(submitPartnerLead).not.toHaveBeenCalled()
    expect(toast.error).toHaveBeenCalledWith(
      'Subdomain may only contain lowercase letters, digits, and hyphens, and cannot start or end with a hyphen'
    )
  })

  it('blocks submission when the password is shorter than 8 characters', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(
      makePublicConfig({ email_verification_enabled: false })
    )

    renderPartnerProgram()
    await screen.findByText('Apply to Become a Partner')

    fillValidBaseForm({
      password: 'weak123',
      confirmPassword: 'weak123',
    })

    fireEvent.click(
      screen.getByRole('button', { name: 'Submit Partner Application' })
    )

    expect(submitPartnerLead).not.toHaveBeenCalled()
    expect(toast.error).toHaveBeenCalledWith(
      'Password must contain between 8 and 128 characters.'
    )
  })

  it('blocks submission when password and confirmation do not match', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(
      makePublicConfig({ email_verification_enabled: false })
    )

    renderPartnerProgram()
    await screen.findByText('Apply to Become a Partner')

    fillValidBaseForm({
      password: 'StrongPass123!',
      confirmPassword: 'DifferentPass123!',
    })

    const confirmInput = screen.getByLabelText(/Confirm password/)
    expect(confirmInput.getAttribute('aria-invalid')).toBe('true')
    expect(screen.getByText('Passwords do not match')).toBeTruthy()

    fireEvent.click(
      screen.getByRole('button', { name: 'Submit Partner Application' })
    )

    expect(submitPartnerLead).not.toHaveBeenCalled()
    expect(toast.error).toHaveBeenCalledWith('Passwords do not match')
  })

  it('captures ref query param on load and reacts to subsequent URL ref changes', async () => {
    window.history.replaceState({}, '', '/partner?ref=PTN_INIT')
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(makePublicConfig())

    renderPartnerProgram()
    await screen.findByText('Apply to Become a Partner')

    await waitFor(() => {
      expect(recordPartnerClick).toHaveBeenCalledWith('PTN_INIT')
    })
    expect(
      (screen.getByLabelText(/Referral Code/) as HTMLInputElement).value
    ).toBe('PTN_INIT')
    expect(
      (screen.getByLabelText(/Referral Code/) as HTMLInputElement).readOnly
    ).toBe(true)
    expect(
      await screen.findByText('Partner referral invitation linked')
    ).toBeTruthy()

    window.history.replaceState({}, '', '/partner?ref=PTN_NEXT')
    fireEvent(window, new PopStateEvent('popstate'))

    await waitFor(() => {
      expect(recordPartnerClick).toHaveBeenCalledWith('PTN_NEXT')
    })
    expect(
      (screen.getByLabelText(/Referral Code/) as HTMLInputElement).value
    ).toBe('PTN_NEXT')
    fillValidBaseForm()
    fireEvent.click(
      screen.getByRole('button', { name: 'Submit Partner Application' })
    )
    await waitFor(() =>
      expect(submitPartnerLead).toHaveBeenCalledWith(
        expect.objectContaining({ referral_code: 'PTN_NEXT' }),
        undefined
      )
    )
  })

  it('enforces 50-char owner email limit and 20-char owner display name limit', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(
      makePublicConfig({ email_verification_enabled: false })
    )

    renderPartnerProgram()
    await screen.findByText('Apply to Become a Partner')

    const emailInput = screen.getByLabelText(/Owner Email/) as HTMLInputElement
    const displayNameInput = screen.getByLabelText(
      /Owner Display Name/
    ) as HTMLInputElement
    expect(emailInput.maxLength).toBe(50)
    expect(displayNameInput.maxLength).toBe(20)

    fillValidBaseForm({
      email: `${'a'.repeat(40)}@example.com`,
    })
    expect(emailInput.getAttribute('aria-invalid')).toBe('true')
    fireEvent.click(
      screen.getByRole('button', { name: 'Submit Partner Application' })
    )
    expect(submitPartnerLead).not.toHaveBeenCalled()
    expect(toast.error).toHaveBeenCalledWith(
      'Please enter a valid email address'
    )

    vi.mocked(toast.error).mockClear()
    fireEvent.change(emailInput, { target: { value: 'valid@studio.test' } })
    fireEvent.change(displayNameInput, { target: { value: 'x'.repeat(21) } })
    expect(displayNameInput.getAttribute('aria-invalid')).toBe('true')
    expect(screen.getByRole('alert').textContent).toBe(
      'Owner display name must be at most 20 characters'
    )
    fireEvent.click(
      screen.getByRole('button', { name: 'Submit Partner Application' })
    )
    expect(submitPartnerLead).not.toHaveBeenCalled()
    expect(toast.error).toHaveBeenCalledWith(
      'Owner display name must be at most 20 characters'
    )
  })

  it('disables application submission while sending email verification code is in flight', async () => {
    vi.mocked(getPartnerPublicConfig).mockResolvedValue(
      makePublicConfig({ email_verification_enabled: true })
    )
    let resolveSendCode: (() => void) | undefined
    vi.mocked(sendPartnerEmailCode).mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          resolveSendCode = resolve
        })
    )

    renderPartnerProgram()
    await screen.findByText('Apply to Become a Partner')

    fireEvent.change(screen.getByLabelText(/Owner Email/), {
      target: { value: 'verified@studio.test' },
    })
    const submitButton = screen.getByRole('button', {
      name: 'Submit Partner Application',
    }) as HTMLButtonElement
    expect(submitButton.disabled).toBe(false)

    fireEvent.click(screen.getByRole('button', { name: 'Send code' }))

    await waitFor(() => {
      expect(submitButton.disabled).toBe(true)
    })

    resolveSendCode?.()

    await waitFor(() => {
      expect(submitButton.disabled).toBe(false)
    })
  })
})
