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
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { RechargeAudit } from '..'

const { requestVerification } = vi.hoisted(() => ({
  requestVerification: vi.fn(),
}))
vi.mock(
  '@/features/auth/secure-verification/hooks/use-secure-verification',
  () => ({
    useSecureVerification: () => ({
      requestVerification,
      isActive: false,
      dialogProps: { state: { phase: 'idle' } },
    }),
  })
)
vi.mock(
  '@/features/auth/secure-verification/components/secure-verification-dialog',
  () => ({
    SecureVerificationDialog: () => null,
  })
)
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      key.replaceAll(/\{\{(\w+)\}\}/g, (_, name: string) =>
        String(params?.[name] ?? '')
      ),
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

const BASE = '/api/adty/admin/task-billing-reviews'
const firstFingerprint = 'a'.repeat(64)
const freshFingerprint = 'b'.repeat(64)
const row = {
  task_id: 17,
  operation_key: '',
  user_id: 25,
  platform: 'openai',
  status: 'AMBIGUOUS',
  quota: 500_000,
  review_reason: 'upstream outcome unknown',
  fingerprint: firstFingerprint,
}
let detail: typeof row & {
  operations?: {
    operation_key: string
    kind: string
    state: string
    payer_kind: string
    payer_team_id: number
    reserved_quota: number
    actual_quota: number
    applied_quota: number
    token_reserved_quota: number
    token_applied_quota: number
    shortfall: number
    attempts: number
  }[]
  resolution?: {
    decision: string
    final_quota: number
    idempotency_key: string
    actual_quota?: number
    applied_quota?: number
    token_applied_quota?: number
    shortfall?: number
    fund_batch_gap?: number
    audit_event_id?: string
  }
}
let listed = row

function renderAudit(ownerMode = false) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <QueryClientProvider client={client}>
      <RechargeAudit ownerMode={ownerMode} />
    </QueryClientProvider>
  )
}

async function editReview(decision = 'settle', amount = '0.000002') {
  const table = await screen.findByRole('table', {
    name: 'Task billing reviews',
  })
  fireEvent.click(within(table).getByRole('button', { name: 'Review' }))
  const select = await screen.findByLabelText('Review outcome')
  fireEvent.change(select, { target: { value: decision } })
  if (decision === 'settle') {
    fireEvent.change(screen.getByLabelText('Final amount (USD)'), {
      target: { value: amount },
    })
  }
  fireEvent.change(screen.getByLabelText('Reason (required)'), {
    target: { value: 'Verified final outcome' },
  })
  fireEvent.change(screen.getByLabelText('Evidence (required)'), {
    target: { value: 'provider-case-123' },
  })
}

async function confirmReview() {
  fireEvent.click(screen.getByRole('button', { name: 'Save review' }))
  const confirm = await screen.findByRole('alertdialog')
  fireEvent.click(within(confirm).getByRole('button', { name: 'Continue' }))
}

beforeEach(() => {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: false,
    media: query,
    onchange: null,
    addListener: vi.fn(),
    removeListener: vi.fn(),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
    dispatchEvent: vi.fn(),
  }))
  localStorage.clear()
  listed = { ...row }
  detail = { ...row }
  requestVerification.mockResolvedValue({ proof_token: 'proof-task' })
  useAuthStore
    .getState()
    .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
  vi.spyOn(api, 'get').mockImplementation(async (url) => {
    let data: unknown = { items: [], total: 0 }
    if (url === BASE) data = { items: [listed] }
    else if (url === `${BASE}/detail`) data = { ...detail }
    else if (url.endsWith('/summary')) data = { orders: 0, site_options: [] }
    return { data: { success: true, data } }
  })
  vi.spyOn(api, 'post').mockResolvedValue({ data: { success: true, data: {} } })
})
afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
  localStorage.clear()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
  requestVerification.mockReset()
})

describe('Root task billing review', () => {
  it('refreshes details and binds the exact eight-field quota request to verification', async () => {
    renderAudit()
    await editReview()
    detail = { ...detail, fingerprint: freshFingerprint }
    await confirmReview()
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    const body = {
      task_id: 17,
      operation_key: '',
      decision: 'settle',
      final_quota: 1,
      reason: 'Verified final outcome',
      evidence: 'provider-case-123',
      expected_fingerprint: freshFingerprint,
      idempotency_key: expect.any(String),
    }
    expect(api.get).toHaveBeenCalledWith(`${BASE}/detail`, {
      params: { task_id: 17 },
    })
    expect(api.post).toHaveBeenCalledWith(
      `${BASE}/resolve`,
      body,
      expect.objectContaining({
        headers: { 'X-Security-Proof': 'proof-task' },
        singleUseAuthorization: true,
      })
    )
    expect(requestVerification).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: 'adty.admin.task_billing_resolve',
        context: body,
      })
    )
  })

  it('accepts operation-key-only targets and rejects fractional quota or missing evidence', async () => {
    listed = { ...row, task_id: 0, operation_key: 'request:orphan-123' }
    detail = { ...listed }
    renderAudit()
    await editReview('settle', '0.000001')
    expect(
      screen
        .getByRole('button', { name: 'Save review' })
        .hasAttribute('disabled')
    ).toBe(true)
    fireEvent.change(screen.getByLabelText('Final amount (USD)'), {
      target: { value: '0.01' },
    })
    fireEvent.change(screen.getByLabelText('Evidence (required)'), {
      target: { value: '' },
    })
    expect(
      screen
        .getByRole('button', { name: 'Save review' })
        .hasAttribute('disabled')
    ).toBe(true)
    fireEvent.change(screen.getByLabelText('Evidence (required)'), {
      target: { value: 'receipt' },
    })
    await confirmReview()
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    expect(api.get).toHaveBeenCalledWith(`${BASE}/detail`, {
      params: { operation_key: 'request:orphan-123' },
    })
    expect(vi.mocked(api.post).mock.calls[0]?.[1]).toEqual(
      expect.objectContaining({
        task_id: 0,
        operation_key: 'request:orphan-123',
        final_quota: 5000,
      })
    )
  })

  it.each([
    { status: 'SUCCESS', forbidden: 'Refund task', allowed: 'Settle task' },
    { status: 'FAILURE', forbidden: 'Settle task', allowed: 'Refund task' },
  ])(
    'blocks the contradictory decision for $status',
    async ({ status, forbidden, allowed }) => {
      listed = { ...row, status }
      detail = { ...listed }
      renderAudit()
      const table = await screen.findByRole('table', {
        name: 'Task billing reviews',
      })
      fireEvent.click(within(table).getByRole('button', { name: 'Review' }))
      await screen.findByLabelText('Review outcome')
      expect(
        screen.getByRole('option', { name: forbidden }).hasAttribute('disabled')
      ).toBe(true)
      expect(
        screen.getByRole('option', { name: allowed }).hasAttribute('disabled')
      ).toBe(false)
    }
  )

  it('keeps Midjourney settlement at the reserved amount and permits a zero refund', async () => {
    listed = { ...row, platform: 'midjourney' }
    detail = { ...listed }
    renderAudit()
    await editReview('settle', '1')
    expect(
      screen.getByLabelText('Final amount (USD)').hasAttribute('readonly')
    ).toBe(true)
    fireEvent.change(screen.getByLabelText('Review outcome'), {
      target: { value: 'refund' },
    })
    await confirmReview()
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    expect(vi.mocked(api.post).mock.calls[0]?.[1]).toEqual(
      expect.objectContaining({ decision: 'refund', final_quota: 0 })
    )
  })

  it('confirms the original Midjourney amount while preserving a settled charge and its shortfall', async () => {
    listed = { ...row, platform: 'midjourney', status: 'SUCCESS', quota: 100 }
    detail = {
      ...listed,
      operations: [
        {
          operation_key: 'mj:17:charge',
          kind: 'mj_charge',
          state: 'settled',
          payer_kind: 'wallet',
          payer_team_id: 0,
          reserved_quota: 0,
          actual_quota: 200,
          applied_quota: 100,
          token_reserved_quota: 0,
          token_applied_quota: 200,
          shortfall: 100,
          attempts: 1,
        },
      ],
    }
    vi.mocked(api.post).mockResolvedValueOnce({
      data: {
        success: true,
        data: {
          decision: 'settle',
          final_quota: 200,
          actual_quota: 200,
          applied_quota: 100,
          shortfall: 100,
          idempotency_key: 'recorded-mj-17',
        },
      },
    })
    renderAudit()
    await editReview('settle', '0.0004')
    const amount = screen.getByLabelText(
      'Final amount (USD)'
    ) as HTMLInputElement
    expect(amount.hasAttribute('readonly')).toBe(true)
    expect(amount.value).toBe('0.0004')
    expect(
      screen.getByText('Current recorded amount', { selector: 'dt' })
        .nextElementSibling?.textContent
    ).toBe('$0.0002')

    await confirmReview()
    await screen.findByText('Billing resolution recorded')
    expect(api.post).toHaveBeenCalledTimes(1)
    expect(vi.mocked(api.post).mock.calls[0]?.[1]).toEqual(
      expect.objectContaining({ decision: 'settle', final_quota: 200 })
    )
    expect(
      screen.getByText('Verified amount (USD)').nextElementSibling?.textContent
    ).toBe('$0.0004')
    expect(
      screen.getByText('Actual charged (USD)').nextElementSibling?.textContent
    ).toBe('$0.0002')
    expect(
      screen.getByText('Shortfall (USD)').nextElementSibling?.textContent
    ).toBe('$0.0002')
  })

  it('rejects an amount above the single-request quota ceiling', async () => {
    renderAudit()
    await editReview('settle', '4294.967296')
    expect(
      screen
        .getByRole('button', { name: 'Save review' })
        .hasAttribute('disabled')
    ).toBe(true)
    expect(api.post).not.toHaveBeenCalled()
  })

  it('refreshes a conflict and requires another explicit confirmation before posting again', async () => {
    vi.mocked(api.post).mockRejectedValueOnce({
      response: { status: 409, data: { success: false } },
    })
    renderAudit()
    await editReview()
    await confirmReview()
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1))
    await screen.findByText(
      'Task facts changed. Review the latest details and confirm again.'
    )
    expect(screen.queryByRole('alertdialog')).toBeNull()
    detail = { ...detail, fingerprint: freshFingerprint }
    await confirmReview()
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.post).mock.calls[1]?.[1]).toEqual(
      expect.objectContaining({ expected_fingerprint: freshFingerprint })
    )
  })

  it('recovers a lost response through recorded details without sending the decision twice', async () => {
    vi.mocked(api.post).mockImplementationOnce(async (_url, body) => {
      const request = body as { idempotency_key: string }
      detail = {
        ...detail,
        resolution: {
          decision: 'settle',
          final_quota: 1,
          idempotency_key: request.idempotency_key,
        },
      }
      throw new Error('connection lost')
    })
    renderAudit()
    await editReview()
    await confirmReview()
    expect(await screen.findByText('Billing resolution recorded')).toBeTruthy()
    expect(api.post).toHaveBeenCalledTimes(1)
  })

  it('shows the verified amount, actual charge and shortfall separately in a recorded resolution', async () => {
    detail = {
      ...row,
      resolution: {
        decision: 'settle',
        final_quota: 150,
        actual_quota: 150,
        applied_quota: 100,
        token_applied_quota: 80,
        shortfall: 50,
        fund_batch_gap: 20,
        audit_event_id: 'audit-task-17',
        idempotency_key: 'recorded-17',
      },
    }
    renderAudit()
    const table = await screen.findByRole('table', {
      name: 'Task billing reviews',
    })
    fireEvent.click(within(table).getByRole('button', { name: 'Review' }))
    await screen.findByText('Billing resolution recorded')
    expect(screen.getByText('Verified amount (USD)')).toBeTruthy()
    expect(screen.getByText('Actual charged (USD)')).toBeTruthy()
    expect(screen.getByText('Shortfall (USD)')).toBeTruthy()
    expect(screen.getByText('$0.0003')).toBeTruthy()
    expect(screen.getByText('$0.0002')).toBeTruthy()
    expect(screen.getByText('$0.0001')).toBeTruthy()
    expect(screen.getByText('audit-task-17')).toBeTruthy()
  })

  it('checks an unknown result before explicitly retrying the identical saved request', async () => {
    vi.mocked(api.post).mockRejectedValueOnce(new Error('connection lost'))
    renderAudit()
    await editReview()
    await confirmReview()
    const check = await screen.findByRole('button', {
      name: 'Check previous request',
    })
    expect(screen.queryByRole('button', { name: 'Save review' })).toBeNull()
    expect(api.post).toHaveBeenCalledTimes(1)
    const firstBody = vi.mocked(api.post).mock.calls[0]?.[1]

    fireEvent.click(check)
    await screen.findByText(
      'No recorded resolution. Confirm again to retry with the same request number.'
    )
    await confirmReview()
    await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2))
    expect(vi.mocked(api.post).mock.calls[1]?.[1]).toEqual(firstBody)
  })

  it('requires reconfirmation when task facts change while the confirmation is open', async () => {
    renderAudit()
    await editReview()
    fireEvent.click(screen.getByRole('button', { name: 'Save review' }))
    const dialog = await screen.findByRole('alertdialog')
    detail = { ...detail, fingerprint: freshFingerprint, status: 'SUCCESS' }
    fireEvent.click(within(dialog).getByRole('button', { name: 'Continue' }))
    await screen.findByText(
      'Task facts changed. Review the latest details and confirm again.'
    )
    expect(api.post).not.toHaveBeenCalled()
    expect(requestVerification).not.toHaveBeenCalled()
  })

  it('keeps the draft and sends no decision when verification is canceled', async () => {
    requestVerification.mockResolvedValueOnce(null)
    renderAudit()
    await editReview()
    await confirmReview()
    await waitFor(() => expect(requestVerification).toHaveBeenCalledTimes(1))
    expect(api.post).not.toHaveBeenCalled()
    expect(
      (screen.getByLabelText('Evidence (required)') as HTMLTextAreaElement)
        .value
    ).toBe('provider-case-123')
  })

  it('does not send a decision when the browser cannot save its request number', async () => {
    renderAudit()
    await editReview()
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('storage blocked')
    })
    await confirmReview()
    expect(
      await screen.findByText(
        'Cannot save the request number. No decision was sent.'
      )
    ).toBeTruthy()
    expect(api.post).not.toHaveBeenCalled()
  })

  it.each([
    { role: ROLE.ADMIN, owner: false },
    { role: ROLE.SUPER_ADMIN, owner: true },
  ])(
    'does not load task billing reviews outside the Root finance workspace ($role/$owner)',
    async ({ role, owner }) => {
      useAuthStore.getState().auth.setUser({
        id: 2,
        username: 'finance',
        role,
        permissions: { admin_permissions: { adty_finance: { read: true } } },
      })
      renderAudit(owner)
      await waitFor(() => expect(api.get).toHaveBeenCalled())
      expect(vi.mocked(api.get).mock.calls.some(([url]) => url === BASE)).toBe(
        false
      )
      expect(
        screen.queryByRole('table', { name: 'Task billing reviews' })
      ).toBeNull()
    }
  )
})
