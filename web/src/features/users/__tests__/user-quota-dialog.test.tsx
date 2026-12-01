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
import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { UserQuotaDialog } from '../components/user-quota-dialog'

const {
  adjustUserQuotaMock,
  requestVerificationMock,
  handleServerErrorMock,
  createIdempotencyKeyMock,
} = vi.hoisted(() => ({
  adjustUserQuotaMock: vi.fn(),
  requestVerificationMock: vi.fn(),
  handleServerErrorMock: vi.fn(),
  createIdempotencyKeyMock: vi.fn(),
}))

vi.mock('../api', () => ({
  adjustUserQuota: (...args: unknown[]) => adjustUserQuotaMock(...args),
}))

vi.mock('../components/users-context', () => ({
  useUsers: () => ({
    requestVerification: requestVerificationMock,
    verificationActive: false,
  }),
}))

vi.mock('@/lib/idempotency', () => ({
  createIdempotencyKey: () => createIdempotencyKeyMock(),
}))

vi.mock('@/lib/handle-server-error', () => ({
  handleServerError: (...args: unknown[]) => handleServerErrorMock(...args),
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

describe('UserQuotaDialog idempotency key binding and rotation (P2-26)', () => {
  let keyCounter = 0

  beforeEach(() => {
    keyCounter = 0
    createIdempotencyKeyMock.mockImplementation(
      () => `idem-key-${++keyCounter}`
    )
    requestVerificationMock.mockResolvedValue({ proof_token: 'quota-proof-1' })
  })

  afterEach(() => {
    cleanup()
    vi.clearAllMocks()
  })

  function fillAddForm() {
    fireEvent.change(
      screen.getByPlaceholderText('Enter amount in {{currency}}'),
      {
        target: { value: '10' },
      }
    )
    fireEvent.change(screen.getByLabelText('Original order'), {
      target: { value: 'ORD-001' },
    })
    fireEvent.change(screen.getByLabelText('Funding source'), {
      target: { value: 'platform_correction' },
    })
    fireEvent.change(screen.getByLabelText('Reason (admins only)'), {
      target: { value: 'Manual credit fix' },
    })
  }

  it('reuses the same key on retry with identical inputs and rotates on field edits or HTTP 409', async () => {
    adjustUserQuotaMock
      .mockRejectedValueOnce({ response: { status: 502 } })
      .mockRejectedValueOnce({ response: { status: 502 } })
      .mockRejectedValueOnce({ response: { status: 502 } })
      .mockRejectedValueOnce({ response: { status: 409 } })
      .mockResolvedValueOnce({ success: true })

    render(
      <UserQuotaDialog
        open
        onOpenChange={vi.fn()}
        userId={101}
        currentQuota={500_000}
        onSuccess={vi.fn()}
      />
    )

    fillAddForm()

    // Attempt 1 (502): generates idem-key-1
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(adjustUserQuotaMock).toHaveBeenCalledTimes(1))
    expect(adjustUserQuotaMock.mock.calls[0][0].idempotency_key).toBe(
      'idem-key-1'
    )

    // Attempt 2 (identical payload retry): MUST reuse idem-key-1
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(adjustUserQuotaMock).toHaveBeenCalledTimes(2))
    expect(adjustUserQuotaMock.mock.calls[1][0].idempotency_key).toBe(
      'idem-key-1'
    )

    // Attempt 3 (change order_ref / reason / funding_source): MUST rotate to idem-key-2
    fireEvent.change(screen.getByLabelText('Original order'), {
      target: { value: 'ORD-002' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(adjustUserQuotaMock).toHaveBeenCalledTimes(3))
    expect(adjustUserQuotaMock.mock.calls[2][0].idempotency_key).toBe(
      'idem-key-2'
    )

    // Attempt 4 (change reason, returns HTTP 409): rotates to idem-key-3 and clears intent
    fireEvent.change(screen.getByLabelText('Reason (admins only)'), {
      target: { value: 'Updated reason' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(adjustUserQuotaMock).toHaveBeenCalledTimes(4))
    expect(adjustUserQuotaMock.mock.calls[3][0].idempotency_key).toBe(
      'idem-key-3'
    )

    // Attempt 5 (same payload right after 409): MUST rotate to idem-key-4
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(adjustUserQuotaMock).toHaveBeenCalledTimes(5))
    expect(adjustUserQuotaMock.mock.calls[4][0].idempotency_key).toBe(
      'idem-key-4'
    )
  })

  it('rotates idempotency key when batchKind or batchSource changes in subtract mode', async () => {
    adjustUserQuotaMock
      .mockRejectedValueOnce({ response: { status: 500 } })
      .mockResolvedValueOnce({ success: true })

    render(
      <UserQuotaDialog
        open
        onOpenChange={vi.fn()}
        userId={101}
        currentQuota={5_000_000}
        onSuccess={vi.fn()}
      />
    )

    fireEvent.click(screen.getByRole('button', { name: 'Subtract' }))
    fireEvent.change(
      screen.getByPlaceholderText('Enter amount in {{currency}}'),
      {
        target: { value: '2' },
      }
    )
    fireEvent.change(screen.getByLabelText('Original order'), {
      target: { value: 'ORD-SUB-1' },
    })
    fireEvent.change(screen.getByLabelText('Batch kind'), {
      target: { value: 'principal' },
    })
    fireEvent.change(screen.getByLabelText('Batch source'), {
      target: { value: 'batch-A' },
    })
    fireEvent.change(screen.getByLabelText('Reason (admins only)'), {
      target: { value: 'Reclaim quota' },
    })

    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(adjustUserQuotaMock).toHaveBeenCalledTimes(1))
    const firstKey = adjustUserQuotaMock.mock.calls[0][0].idempotency_key

    fireEvent.change(screen.getByLabelText('Batch source'), {
      target: { value: 'batch-B' },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }))
    await waitFor(() => expect(adjustUserQuotaMock).toHaveBeenCalledTimes(2))
    const secondKey = adjustUserQuotaMock.mock.calls[1][0].idempotency_key

    expect(secondKey).not.toBe(firstKey)
  })
})
