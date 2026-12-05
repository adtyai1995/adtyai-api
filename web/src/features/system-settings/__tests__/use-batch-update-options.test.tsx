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
import { act, cleanup, renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { SystemOptionVerificationProvider } from '../components/option-verification-provider'
import { useSystemOptions } from '../hooks/use-system-options'
import {
  useBatchUpdateOptions,
  useUpdateOption,
} from '../hooks/use-update-option'

const {
  getSystemOptionsMock,
  updateSystemOptionMock,
  toastSuccessMock,
  handleServerErrorMock,
  requestVerificationMock,
} = vi.hoisted(() => ({
  getSystemOptionsMock: vi.fn(),
  updateSystemOptionMock: vi.fn(),
  toastSuccessMock: vi.fn(),
  handleServerErrorMock: vi.fn(),
  requestVerificationMock: vi.fn(),
}))

vi.mock('../api', () => ({
  getSystemOptions: () => getSystemOptionsMock(),
  updateSystemOption: (...args: unknown[]) => updateSystemOptionMock(...args),
}))

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: requestVerificationMock,
    isActive: false,
    cancel: vi.fn(),
    dialogProps: {
      state: { phase: 'idle' },
      onCancel: vi.fn(),
      onRetry: vi.fn(),
      onInputChange: vi.fn(),
      onVerify: vi.fn(),
    },
  }),
  SecureVerificationDialog: () => null,
}))

vi.mock('sonner', () => ({
  toast: {
    success: (...args: unknown[]) => toastSuccessMock(...args),
    error: vi.fn(),
  },
}))

vi.mock('@/lib/handle-server-error', () => ({
  handleServerError: (...args: unknown[]) => handleServerErrorMock(...args),
}))

function createWrapper(withVerificationProvider = false) {
  const queryClient = new QueryClient({
    defaultOptions: { mutations: { retry: false } },
  })
  return function Wrapper({ children }: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>
        {withVerificationProvider ? (
          <SystemOptionVerificationProvider>
            {children}
          </SystemOptionVerificationProvider>
        ) : (
          children
        )}
      </QueryClientProvider>
    )
  }
}

describe('useBatchUpdateOptions', () => {
  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  it.each([
    'PasswordRegisterEnabled',
    'DisplayTokenStatEnabled',
    'fetch_setting.allow_private_ip',
  ])(
    'updates the settings reader after saving non-secret %s without refetching',
    async (key) => {
      getSystemOptionsMock.mockResolvedValue({
        success: true,
        message: '',
        data: [{ key, value: 'true' }],
      })
      updateSystemOptionMock.mockResolvedValue({ success: true, message: '' })
      requestVerificationMock.mockResolvedValue({ proof_token: 'proof-option' })
      const { result } = renderHook(
        () => ({ options: useSystemOptions(), batch: useBatchUpdateOptions() }),
        { wrapper: createWrapper(true) }
      )
      await waitFor(() => {
        expect(result.current.options.data?.data).toEqual([
          { key, value: 'true' },
        ])
      })

      await act(async () => {
        await result.current.batch.updateBatch([{ key, value: false }])
      })

      await waitFor(() => {
        expect(result.current.options.data?.data).toEqual([
          { key, value: 'false' },
        ])
      })
      expect(getSystemOptionsMock).toHaveBeenCalledTimes(1)
    }
  )

  it('keeps saved credentials out of settings readers and publishes only their configured status', async () => {
    getSystemOptionsMock.mockResolvedValue({
      success: true,
      message: '',
      data: [{ key: 'SystemName', value: 'ADTY' }],
    })
    updateSystemOptionMock.mockResolvedValue({ success: true, message: '' })
    requestVerificationMock.mockResolvedValue({ proof_token: 'proof-option' })
    const { result } = renderHook(
      () => ({ options: useSystemOptions(), batch: useBatchUpdateOptions() }),
      { wrapper: createWrapper(true) }
    )
    await waitFor(() => expect(result.current.options.isSuccess).toBe(true))

    await act(async () => {
      await result.current.batch.updateBatch([
        { key: 'SMTPToken', value: 'smtp-test-credential' },
        { key: 'ResendApiKey', value: 'resend-test-credential' },
        { key: 'TurnstileSecretKey', value: 'turnstile-test-credential' },
        { key: 'adty_bepusdt.secret', value: 'bepusdt-test-credential' },
      ])
    })

    await waitFor(() => {
      expect(result.current.options.data?.data).toEqual([
        { key: 'SystemName', value: 'ADTY' },
        { key: 'ResendKeyConfigured', value: 'true' },
        { key: 'TurnstileSecretConfigured', value: 'true' },
        { key: 'BEpusdtSecretConfigured', value: 'true' },
      ])
    })
    expect(getSystemOptionsMock).toHaveBeenCalledTimes(1)
  })

  it('emits only a single success toast after updating multiple keys', async () => {
    updateSystemOptionMock.mockResolvedValue({ success: true, message: '' })

    const { result } = renderHook(() => useBatchUpdateOptions(), {
      wrapper: createWrapper(),
    })

    const savedOrder: string[] = []
    let outcome:
      | Awaited<ReturnType<typeof result.current.updateBatch>>
      | undefined
    await act(async () => {
      outcome = await result.current.updateBatch(
        [
          { key: 'KeyA', value: '1' },
          { key: 'KeyB', value: true },
          { key: 'KeyC', value: 42 },
        ],
        {
          onItemSaved: (entry) => savedOrder.push(entry.key),
        }
      )
    })

    expect(outcome).toEqual({
      succeeded: true,
      savedKeys: ['KeyA', 'KeyB', 'KeyC'],
    })
    expect(savedOrder).toEqual(['KeyA', 'KeyB', 'KeyC'])
    expect(updateSystemOptionMock).toHaveBeenCalledTimes(3)
    expect(toastSuccessMock).toHaveBeenCalledTimes(1)
    expect(handleServerErrorMock).not.toHaveBeenCalled()
  })

  it('stops on first error, preserves partial progress, and handles error centrally', async () => {
    updateSystemOptionMock
      .mockResolvedValueOnce({ success: true, message: '' })
      .mockResolvedValueOnce({ success: false, message: 'boom' })

    const { result } = renderHook(() => useBatchUpdateOptions(), {
      wrapper: createWrapper(),
    })

    let outcome:
      | Awaited<ReturnType<typeof result.current.updateBatch>>
      | undefined
    await act(async () => {
      outcome = await result.current.updateBatch([
        { key: 'KeyA', value: '1' },
        { key: 'KeyB', value: 'bad' },
        { key: 'KeyC', value: '3' },
      ])
    })

    expect(outcome?.succeeded).toBe(false)
    expect(outcome?.savedKeys).toEqual(['KeyA'])
    expect(outcome?.failedKey).toBe('KeyB')
    expect(updateSystemOptionMock).toHaveBeenCalledTimes(2)
    expect(toastSuccessMock).not.toHaveBeenCalled()
    expect(handleServerErrorMock).toHaveBeenCalledTimes(1)
  })

  it('requests per-key option.security.update proof for known security-boundary and BEpusdt keys in a mixed batch', async () => {
    updateSystemOptionMock.mockResolvedValue({ success: true, message: '' })
    requestVerificationMock
      .mockResolvedValueOnce({ proof_token: 'proof-server-address' })
      .mockResolvedValueOnce({ proof_token: 'proof-bepusdt-secret' })

    const { result } = renderHook(() => useBatchUpdateOptions(), {
      wrapper: createWrapper(true),
    })

    let outcome:
      | Awaited<ReturnType<typeof result.current.updateBatch>>
      | undefined
    await act(async () => {
      outcome = await result.current.updateBatch([
        { key: 'SystemName', value: 'ADTY' },
        { key: 'ServerAddress', value: 'https://console.example.com' },
        { key: 'adty_bepusdt.secret', value: 'sec-123' },
      ])
    })

    expect(outcome).toEqual({
      succeeded: true,
      savedKeys: ['SystemName', 'ServerAddress', 'adty_bepusdt.secret'],
    })
    expect(requestVerificationMock).toHaveBeenCalledTimes(2)
    expect(requestVerificationMock).toHaveBeenNthCalledWith(
      1,
      expect.objectContaining({
        scope: 'option.security.update',
        context: { key: 'ServerAddress' },
      })
    )
    expect(requestVerificationMock).toHaveBeenNthCalledWith(
      2,
      expect.objectContaining({
        scope: 'option.security.update',
        context: { key: 'adty_bepusdt.secret' },
      })
    )
    expect(updateSystemOptionMock).toHaveBeenNthCalledWith(
      1,
      { key: 'SystemName', value: 'ADTY' },
      undefined
    )
    expect(updateSystemOptionMock).toHaveBeenNthCalledWith(
      2,
      { key: 'ServerAddress', value: 'https://console.example.com' },
      'proof-server-address'
    )
    expect(updateSystemOptionMock).toHaveBeenNthCalledWith(
      3,
      { key: 'adty_bepusdt.secret', value: 'sec-123' },
      'proof-bepusdt-secret'
    )
  })

  it('recovers from 403 SECURITY_PROOF_REQUIRED for an unlisted key by verifying and retrying', async () => {
    updateSystemOptionMock
      .mockRejectedValueOnce({
        response: {
          status: 403,
          data: {
            success: false,
            code: 'SECURITY_PROOF_REQUIRED',
            message: 'Additional verification required',
          },
        },
      })
      .mockResolvedValueOnce({ success: true, message: '' })
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-future-boundary',
    })

    const { result } = renderHook(() => useUpdateOption(), {
      wrapper: createWrapper(true),
    })

    await act(async () => {
      await result.current.mutateAsync({
        key: 'future_security_boundary.flag',
        value: 'true',
      })
    })

    expect(requestVerificationMock).toHaveBeenCalledTimes(1)
    expect(requestVerificationMock).toHaveBeenCalledWith(
      expect.objectContaining({
        scope: 'option.security.update',
        context: { key: 'future_security_boundary.flag' },
      })
    )
    expect(updateSystemOptionMock).toHaveBeenNthCalledWith(
      1,
      { key: 'future_security_boundary.flag', value: 'true' },
      undefined
    )
    expect(updateSystemOptionMock).toHaveBeenNthCalledWith(
      2,
      { key: 'future_security_boundary.flag', value: 'true' },
      'proof-future-boundary'
    )
    expect(toastSuccessMock).toHaveBeenCalledTimes(1)
    expect(handleServerErrorMock).not.toHaveBeenCalled()
  })

  it('aborts silently without error toast when the administrator cancels verification mid-batch', async () => {
    updateSystemOptionMock.mockResolvedValue({ success: true, message: '' })
    requestVerificationMock.mockResolvedValueOnce(null)

    const { result } = renderHook(() => useBatchUpdateOptions(), {
      wrapper: createWrapper(true),
    })

    let outcome:
      | Awaited<ReturnType<typeof result.current.updateBatch>>
      | undefined
    await act(async () => {
      outcome = await result.current.updateBatch([
        { key: 'SystemName', value: 'ADTY' },
        { key: 'adty_bepusdt.enabled', value: true },
        { key: 'adty_bepusdt.base_url', value: 'https://pay.example.com' },
      ])
    })

    expect(outcome).toEqual({
      succeeded: false,
      savedKeys: ['SystemName'],
      failedKey: 'adty_bepusdt.enabled',
      cancelled: true,
    })
    expect(updateSystemOptionMock).toHaveBeenCalledTimes(1)
    expect(handleServerErrorMock).not.toHaveBeenCalled()
    expect(toastSuccessMock).not.toHaveBeenCalled()
  })
})
