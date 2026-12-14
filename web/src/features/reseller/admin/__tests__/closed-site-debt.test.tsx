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
import '@testing-library/jest-dom/vitest'
import { webcrypto } from 'node:crypto'

import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { AxiosError, AxiosHeaders, type AxiosResponse } from 'axios'
import { createInstance } from 'i18next'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { ClosedSiteDebtPanel } from '../components/closed-site-debt-panel'

function response(data: unknown): AxiosResponse<unknown> {
  return {
    data: { success: true, data },
    status: 200,
    statusText: 'OK',
    headers: {},
    config: { headers: new AxiosHeaders() },
  }
}

describe('Root closed-site offline repayment', () => {
  const i18n = createInstance()
  let client: QueryClient
  let debts: {
    offsets: {
      id: number
      scope: string
      owner_key: string
      pending_negative_usd: string
    }[]
    repayments: unknown[]
    requested_repayment?: { id: number }
  }

  beforeEach(async () => {
    localStorage.clear()
    vi.stubGlobal('crypto', webcrypto)
    await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
    client = new QueryClient({
      defaultOptions: {
        queries: { retry: false, gcTime: 0 },
        mutations: { retry: false },
      },
    })
    useAuthStore
      .getState()
      .auth.setUser({ id: 1, username: 'root', role: ROLE.SUPER_ADMIN })
    debts = {
      offsets: [
        {
          id: 7,
          scope: 'site_earning',
          owner_key: 'site:42',
          pending_negative_usd: '5.00000001',
        },
      ],
      repayments: [],
    }
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/adty/admin/sites/42/debt-repayments') {
        return response(debts)
      }
      if (url === '/api/verify/methods') {
        return response({
          scope: 'adty.admin.site_debt_repayment',
          methods: [{ method: '2fa', available: true }],
          password_encryption_enabled: false,
        })
      }
      throw new Error(`Unexpected GET ${url}`)
    })
    vi.spyOn(api, 'post').mockImplementation(async (url) => {
      if (url === '/api/verify') {
        return response({
          proof_token: 'synthetic-debt-proof',
          scope: 'adty.admin.site_debt_repayment',
          method: '2fa',
          expires_at: Date.now() / 1000 + 60,
        })
      }
      if (url === '/api/adty/admin/sites/42/debt-repayments') {
        debts = {
          offsets: [],
          repayments: [
            {
              id: 12,
              amount_usd: '5.00000001',
              proof: 'bank receipt 123',
              reason: 'Verified original debt',
              created_at: 1796601600,
            },
          ],
        }
        return response({ repayment: debts.repayments[0], replayed: false })
      }
      throw new Error(`Unexpected POST ${url}`)
    })
  })

  afterEach(() => {
    cleanup()
    client.clear()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
    localStorage.clear()
    useAuthStore.getState().auth.reset()
  })

  function mount(status: 'closed' | 'active' = 'closed') {
    return render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <ClosedSiteDebtPanel siteId={42} siteStatus={status} />
        </QueryClientProvider>
      </I18nextProvider>
    )
  }

  async function fillReceipt(amount = '5.00000001') {
    fireEvent.click(
      await screen.findByRole('button', { name: 'Record offline repayment' })
    )
    fireEvent.change(screen.getByLabelText('Repayment for debt #7 (USD)'), {
      target: { value: amount },
    })
    fireEvent.change(screen.getByLabelText('Payment evidence'), {
      target: { value: 'bank receipt 123' },
    })
    fireEvent.change(screen.getByLabelText('Reason'), {
      target: { value: 'Verified original debt' },
    })
  }

  async function confirmIdentity() {
    fireEvent.change(
      await screen.findByRole('textbox', { name: 'Authenticator code' }),
      { target: { value: '123456' } }
    )
    fireEvent.click(screen.getByRole('button', { name: 'Verify' }))
  }

  it('binds exact eight-decimal allocations and receipt to verification, then refreshes the remaining debt', async () => {
    mount()
    await fillReceipt()
    fireEvent.click(screen.getByRole('button', { name: 'Record repayment' }))
    await confirmIdentity()
    await waitFor(() =>
      expect(api.post).toHaveBeenCalledWith(
        '/api/adty/admin/sites/42/debt-repayments',
        expect.objectContaining({
          proof: 'bank receipt 123',
          reason: 'Verified original debt',
          allocations: [{ offset_id: 7, amount_usd: '5.00000001' }],
        }),
        expect.objectContaining({
          headers: expect.objectContaining({
            'X-Security-Proof': 'synthetic-debt-proof',
          }),
        })
      )
    )
    const write = vi
      .mocked(api.post)
      .mock.calls.find(([url]) => url.endsWith('/debt-repayments'))
    const body = write?.[1] as { idempotency_key: string }
    expect(body.idempotency_key).toBeTruthy()
    expect(api.post).toHaveBeenCalledWith(
      '/api/verify',
      expect.objectContaining({
        scope: 'adty.admin.site_debt_repayment',
        context: {
          site_id: 42,
          proof: 'bank receipt 123',
          reason: 'Verified original debt',
          idempotency_key: body.idempotency_key,
          allocations: [{ offset_id: 7, amount_usd: '5.00000001' }],
        },
      }),
      expect.anything()
    )
    expect(await screen.findByText('No outstanding debt')).toBeVisible()
    expect(await screen.findByText('bank receipt 123')).toBeVisible()
  })

  it('rejects excessive allocations and empty evidence before requesting verification', async () => {
    mount()
    await fillReceipt('5.00000002')
    fireEvent.click(screen.getByRole('button', { name: 'Record repayment' }))
    expect(
      await screen.findByText('Repayment exceeds the outstanding debt')
    ).toBeVisible()
    expect(api.post).not.toHaveBeenCalled()
    fireEvent.change(screen.getByLabelText('Repayment for debt #7 (USD)'), {
      target: { value: '1' },
    })
    fireEvent.change(screen.getByLabelText('Payment evidence'), {
      target: { value: '' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Record repayment' }))
    expect(
      await screen.findByText('Payment evidence is required')
    ).toBeVisible()
    expect(api.post).not.toHaveBeenCalled()
  })

  it('recovers an unknown result with the same key and unchanged allocation after reopening', async () => {
    const post = vi.mocked(api.post)
    const original = post.getMockImplementation()
    if (!original) throw new Error('Expected network boundary fixture')
    let attempts = 0
    post.mockImplementation(async (...args) => {
      if (args[0].endsWith('/debt-repayments') && attempts++ === 0) {
        throw new Error('Connection lost after submit')
      }
      return original(...args)
    })
    mount()
    await fillReceipt()
    fireEvent.click(screen.getByRole('button', { name: 'Record repayment' }))
    await confirmIdentity()
    expect(
      await screen.findByText(
        'The repayment result is unknown. Retry the same request before recording another payment.'
      )
    ).toBeVisible()
    expect(screen.getByLabelText('Payment evidence')).toBeDisabled()
    fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
    fireEvent.click(
      await screen.findByRole('button', { name: 'Record offline repayment' })
    )
    fireEvent.click(screen.getByRole('button', { name: 'Retry repayment' }))
    await confirmIdentity()
    await screen.findByText('No outstanding debt')
    const writes = post.mock.calls.filter(([url]) =>
      url.endsWith('/debt-repayments')
    )
    expect(writes).toHaveLength(2)
    expect(writes[1][1]).toEqual(writes[0][1])
  })

  it('keeps receipt queries and repayment controls unavailable to non-Root and active sites', () => {
    const view = mount('active')
    expect(
      screen.queryByRole('button', { name: 'Record offline repayment' })
    ).not.toBeInTheDocument()
    view.unmount()
    useAuthStore
      .getState()
      .auth.setUser({ id: 2, username: 'admin', role: ROLE.ADMIN })
    mount()
    expect(screen.queryByText('Closed-site debt')).not.toBeInTheDocument()
    expect(api.get).not.toHaveBeenCalled()
  })

  it('retains only the original key and digest across remount, then replays the exact request', async () => {
    const post = vi.mocked(api.post)
    const original = post.getMockImplementation()
    if (!original) throw new Error('Expected network boundary fixture')
    let attempts = 0
    post.mockImplementation(async (...args) => {
      if (args[0].endsWith('/debt-repayments') && attempts++ === 0) {
        throw new Error('Connection lost after submit')
      }
      return original(...args)
    })
    const view = mount()
    await fillReceipt()
    fireEvent.click(screen.getByRole('button', { name: 'Record repayment' }))
    await confirmIdentity()
    await screen.findByText(
      'The repayment result is unknown. Retry the same request before recording another payment.'
    )
    const stored = localStorage.getItem('adty-site-debt:1:42')
    expect(stored).not.toBeNull()
    expect(stored).not.toContain('bank receipt 123')
    expect(stored).not.toContain('Verified original debt')
    view.unmount()
    client.clear()
    mount()
    await fillReceipt()
    fireEvent.click(screen.getByRole('button', { name: 'Retry repayment' }))
    await confirmIdentity()
    await screen.findByText('No outstanding debt')
    const writes = post.mock.calls.filter(([url]) =>
      url.endsWith('/debt-repayments')
    )
    expect(writes).toHaveLength(2)
    expect(writes[1][1]).toEqual(writes[0][1])
    expect(localStorage.getItem('adty-site-debt:1:42')).toBeNull()
  })

  it('keeps a first explicit conflict editable instead of treating it as an unknown commit', async () => {
    const post = vi.mocked(api.post)
    const original = post.getMockImplementation()
    if (!original) throw new Error('Expected network boundary fixture')
    post.mockImplementation(async (...args) => {
      if (args[0].endsWith('/debt-repayments')) {
        throw new AxiosError(
          'Receipt is already recorded',
          'ERR_BAD_REQUEST',
          undefined,
          undefined,
          { ...response({}), status: 409 }
        )
      }
      return original(...args)
    })
    mount()
    await fillReceipt()
    fireEvent.click(screen.getByRole('button', { name: 'Record repayment' }))
    await confirmIdentity()
    await waitFor(() =>
      expect(screen.getByLabelText('Payment evidence')).toBeEnabled()
    )
    expect(
      screen.queryByText(
        'The repayment result is unknown. Retry the same request before recording another payment.'
      )
    ).not.toBeInTheDocument()
    expect(localStorage.getItem('adty-site-debt:1:42')).toBeNull()
  })

  it('locates a committed original key after remount without sending a second write', async () => {
    localStorage.setItem(
      'adty-site-debt:1:42',
      JSON.stringify({ key: 'original-request', digest: 'a'.repeat(64) })
    )
    debts = { offsets: [], repayments: [], requested_repayment: { id: 24 } }
    mount()
    await screen.findByText('No outstanding debt')
    await waitFor(() =>
      expect(localStorage.getItem('adty-site-debt:1:42')).toBeNull()
    )
    expect(api.get).toHaveBeenCalledWith(
      '/api/adty/admin/sites/42/debt-repayments',
      expect.objectContaining({
        headers: { 'Idempotency-Key': 'original-request' },
      })
    )
    expect(api.post).not.toHaveBeenCalled()
  })

  it('refuses changed recovery details and preserves the original key', async () => {
    localStorage.setItem(
      'adty-site-debt:1:42',
      JSON.stringify({ key: 'original-request', digest: 'a'.repeat(64) })
    )
    mount()
    await fillReceipt('1')
    fireEvent.click(screen.getByRole('button', { name: 'Retry repayment' }))
    expect(
      await screen.findByText(
        'Re-enter the original repayment details to recover the previous request.'
      )
    ).toBeVisible()
    expect(api.post).not.toHaveBeenCalled()
    expect(localStorage.getItem('adty-site-debt:1:42')).toContain(
      'original-request'
    )
  })

  it('does not send a repayment when its recovery number cannot be saved', async () => {
    mount()
    await fillReceipt('1')
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
      throw new Error('Storage blocked')
    })
    fireEvent.click(screen.getByRole('button', { name: 'Record repayment' }))
    expect(
      await screen.findByText(
        'This repayment was not sent. Allow browser storage and retry.'
      )
    ).toBeVisible()
    expect(api.post).not.toHaveBeenCalled()
  })
})
