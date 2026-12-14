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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import type { LogCleanupTask } from '../../types'
import { HistoryLogCleanup } from '../history-log-cleanup'

const {
  getCurrentLogCleanupTaskMock,
  getSystemTaskMock,
  startLogCleanupTaskMock,
} = vi.hoisted(() => ({
  getCurrentLogCleanupTaskMock: vi.fn(),
  getSystemTaskMock: vi.fn(),
  startLogCleanupTaskMock: vi.fn(),
}))

vi.mock('../../api', () => ({
  getCurrentLogCleanupTask: () => getCurrentLogCleanupTaskMock(),
  getSystemTask: (...args: unknown[]) => getSystemTaskMock(...args),
  startLogCleanupTask: (timestamp: number) =>
    startLogCleanupTaskMock(timestamp),
  cancelSystemTask: vi.fn(),
}))

vi.mock('@/components/datetime-picker', () => ({
  DateTimePicker: () => null,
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

const runningTask: LogCleanupTask = {
  id: 1,
  task_id: 'task-cleanup-1',
  type: 'log_cleanup',
  status: 'running',
  created_at: 1700000000,
  updated_at: 1700000000,
  state: { progress: 40, processed: 40, total: 100, remaining: 60 },
}

describe('HistoryLogCleanup visibility-aware non-overlapping polling (P3-8)', () => {
  let visibilityState: DocumentVisibilityState = 'visible'

  beforeEach(() => {
    vi.useFakeTimers()
    getCurrentLogCleanupTaskMock
      .mockReset()
      .mockResolvedValue({ success: true, data: null })
    getSystemTaskMock.mockReset()
    startLogCleanupTaskMock.mockReset().mockResolvedValue({
      success: true,
      data: {
        ...runningTask,
        status: 'succeeded',
        result: { deleted_count: 0 },
      },
    })
    visibilityState = 'visible'
    Object.defineProperty(document, 'visibilityState', {
      configurable: true,
      get: () => visibilityState,
    })
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      onchange: null,
      addListener: vi.fn(),
      removeListener: vi.fn(),
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      dispatchEvent: () => false,
    }))
    vi.stubGlobal(
      'ResizeObserver',
      class {
        observe() {}
        unobserve() {}
        disconnect() {}
      }
    )
  })

  afterEach(() => {
    cleanup()
    vi.useRealTimers()
    vi.unstubAllGlobals()
    vi.clearAllMocks()
  })

  it.each([
    ['90 days', '2026-02-19T12:00:00Z'],
    ['180 days', '2025-11-21T12:00:00Z'],
  ])(
    'submits exactly %s of elapsed time when the browser crosses daylight saving',
    async (label, cutoff) => {
      vi.useRealTimers()
      vi.useFakeTimers({ toFake: ['Date'] })
      vi.setSystemTime(new Date('2026-05-20T12:00:00Z'))

      await act(async () => {
        render(<HistoryLogCleanup />)
      })
      fireEvent.click(screen.getByRole('button', { name: label }))
      fireEvent.click(screen.getByRole('button', { name: 'Clean logs' }))
      await screen.findByRole('alertdialog', { name: 'Confirm log cleanup' })
      fireEvent.click(screen.getByRole('button', { name: 'Delete logs' }))

      await waitFor(() =>
        expect(startLogCleanupTaskMock).toHaveBeenCalledWith(
          Date.parse(cutoff) / 1000
        )
      )
    }
  )

  it('pauses polling while hidden, resumes on visible, and prevents overlapping requests', async () => {
    getCurrentLogCleanupTaskMock.mockResolvedValue({
      success: true,
      data: runningTask,
    })

    let resolveInFlight: ((value: unknown) => void) | undefined
    getSystemTaskMock.mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          resolveInFlight = resolve
        })
    )

    render(<HistoryLogCleanup />)

    await act(async () => {
      await Promise.resolve()
    })

    // First scheduled poll fires after 1000ms and remains in-flight.
    await act(async () => {
      vi.advanceTimersByTime(1000)
    })
    expect(getSystemTaskMock).toHaveBeenCalledTimes(1)

    // Advancing another 5000ms while first request is still pending MUST NOT fire overlapping polls.
    await act(async () => {
      vi.advanceTimersByTime(5000)
    })
    expect(getSystemTaskMock).toHaveBeenCalledTimes(1)

    // Complete first poll, then hide tab before next timer fires.
    getSystemTaskMock.mockResolvedValue({
      success: true,
      data: runningTask,
    })
    await act(async () => {
      resolveInFlight?.({ success: true, data: runningTask })
      await Promise.resolve()
    })

    visibilityState = 'hidden'
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
      vi.advanceTimersByTime(5000)
    })
    expect(getSystemTaskMock).toHaveBeenCalledTimes(1)

    // Returning to visible resumes polling immediately.
    visibilityState = 'visible'
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
      await Promise.resolve()
    })
    expect(getSystemTaskMock).toHaveBeenCalledTimes(2)
  })
})
