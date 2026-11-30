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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { getCoreRowModel, useReactTable } from '@tanstack/react-table'
import {
  cleanup,
  fireEvent,
  render,
  renderHook,
  screen,
  waitFor,
} from '@testing-library/react'
import type { ReactElement } from 'react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import { ChannelCard } from '../components/channel-card'
import {
  SupplyCostCell,
  UsedQuotaCell,
  PriorityCell,
  UpstreamUpdateTags,
  WeightCell,
} from '../components/channel-column-cells'
import { useChannelsColumns } from '../components/channels-columns'
import type { TagRow } from '../lib'
import type { Channel } from '../types'

const permissionsState = {
  canWrite: false,
  canOperate: false,
  sensitiveVisible: true,
}

const openModalMock = vi.fn()
const setCurrentRowMock = vi.fn()
const updateChannelMock = vi.fn()

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'en', resolvedLanguage: 'en' },
  }),
}))

vi.mock('../hooks/use-channel-permissions', () => ({
  useChannelPermissions: () => ({
    canRead: true,
    canWrite: permissionsState.canWrite,
    canOperate: permissionsState.canOperate,
  }),
}))

vi.mock('../components/channels-provider', () => ({
  useChannels: () => ({
    sensitiveVisible: permissionsState.sensitiveVisible,
    setCurrentRow: setCurrentRowMock,
    upstream: {
      openModal: openModalMock,
    },
  }),
}))

vi.mock('../api', async (importOriginal) => {
  const actual = await importOriginal<typeof import('../api')>()
  return {
    ...actual,
    updateChannel: (...args: unknown[]) => updateChannelMock(...args),
  }
})

function renderWithQueryClient(ui: ReactElement) {
  const queryClient = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  return render(
    <QueryClientProvider client={queryClient}>{ui}</QueryClientProvider>
  )
}

const baseChannel: Channel = {
  id: 101,
  type: 1,
  name: 'Primary OpenAI',
  key: 'sk-test',
  status: 1,
  models: 'gpt-4o',
  group: 'default',
  priority: 10,
  weight: 5,
  balance: 12.5,
  balance_updated_time: 0,
  used_quota: 500_000,
  response_time: 120,
  test_time: 0,
  created_time: 0,
  other: '',
  other_info: '',
  remark: '',
  max_input_tokens: 0,
  channel_info: {
    is_multi_key: false,
    multi_key_size: 0,
    multi_key_polling_index: 0,
    multi_key_mode: 'random',
  },
  settings: JSON.stringify({
    upstream_model_update_check_enabled: true,
    upstream_model_update_last_detected_models: ['gpt-5'],
    upstream_model_update_last_removed_models: ['gpt-3.5-turbo'],
  }),
}

const tagRow: TagRow = {
  ...baseChannel,
  id: -1,
  tag: 'prod',
  children: [baseChannel],
}

beforeEach(() => {
  permissionsState.canWrite = false
  permissionsState.canOperate = false
  openModalMock.mockReset()
  setCurrentRowMock.mockReset()
  permissionsState.sensitiveVisible = true
  updateChannelMock.mockReset()
  updateChannelMock.mockResolvedValue({ success: true })
})

afterEach(() => {
  cleanup()
})

describe('channels-columns permission gating (S10-P1-01)', () => {
  test('disables PriorityCell, WeightCell (channel and tag rows) and UpstreamUpdateTags when canWrite is false', () => {
    renderWithQueryClient(
      <div>
        <PriorityCell channel={baseChannel} />
        <WeightCell channel={baseChannel} />
        <PriorityCell channel={tagRow} />
        <WeightCell channel={tagRow} />
        <UpstreamUpdateTags channel={baseChannel} />
      </div>
    )

    const buttons = screen.getAllByRole('button')
    expect(buttons.length).toBeGreaterThanOrEqual(12)
    for (const button of buttons) {
      expect(button).toBeDisabled()
    }

    fireEvent.click(screen.getByText('+1'))
    fireEvent.click(screen.getByText('-1'))
    expect(openModalMock).not.toHaveBeenCalled()
    expect(setCurrentRowMock).not.toHaveBeenCalled()
  })

  test('enables PriorityCell, WeightCell and UpstreamUpdateTags click actions when canWrite is true', () => {
    permissionsState.canWrite = true
    renderWithQueryClient(
      <div>
        <PriorityCell channel={baseChannel} />
        <WeightCell channel={tagRow} />
        <UpstreamUpdateTags channel={baseChannel} />
      </div>
    )

    const buttons = screen.getAllByRole('button')
    expect(buttons.length).toBeGreaterThanOrEqual(6)
    for (const button of buttons) {
      expect(button).toBeEnabled()
    }

    fireEvent.click(screen.getByText('+1'))
    expect(setCurrentRowMock).toHaveBeenCalledWith(baseChannel)
    expect(openModalMock).toHaveBeenCalledWith(
      baseChannel,
      ['gpt-5'],
      ['gpt-3.5-turbo'],
      'add'
    )
  })

  test('places supply cost immediately before used quota and narrows the identity columns', () => {
    const { result } = renderHook(() => useChannelsColumns())
    const columns = result.current
    const headers = columns.map((column) => column.header)
    expect(headers).toContain('Supply cost')
    expect(headers[headers.indexOf('Supply cost') + 1]).toBe('Used')
    expect(headers).not.toContain('Used / Remaining')
    for (const [header, oldWidth] of [
      ['Name', 260],
      ['Type', 220],
      ['Status', 120],
    ] as const) {
      expect(
        columns.find((column) => column.header === header)?.size
      ).toBeLessThan(oldWidth)
    }
  })

  test('shows used quota without exposing a remaining balance on channels or tags', () => {
    renderWithQueryClient(
      <>
        <UsedQuotaCell channel={baseChannel} />
        <UsedQuotaCell channel={tagRow} />
      </>
    )
    expect(screen.getAllByText(/\$1(?:\.0+)?$/)).toHaveLength(2)
    expect(screen.queryByText('$12.5')).not.toBeInTheDocument()
  })

  test('shows the supply cost editor before used quota in card view', () => {
    permissionsState.canWrite = true
    function CostCard() {
      const columns = useChannelsColumns().filter(
        (column) =>
          'accessorKey' in column &&
          ['used_quota', 'supply_cost_multiplier'].includes(
            String(column.accessorKey)
          )
      )
      const table = useReactTable({
        data: [{ ...baseChannel, supply_cost_multiplier: 0.7 }],
        columns,
        getCoreRowModel: getCoreRowModel(),
      })
      return (
        <ChannelCard row={table.getRowModel().rows[0]} isSelected={false} />
      )
    }
    renderWithQueryClient(<CostCard />)
    expect(screen.getAllByRole('term').map((term) => term.textContent)).toEqual(
      ['Supply cost', 'Used', 'Response', 'Last Tested']
    )
    expect(screen.getByRole('textbox', { name: 'Supply cost' })).toHaveValue(
      '0.700x'
    )
  })

  test.each([
    ['0.700x', 0.7],
    ['0.8', 0.8],
    ['0', 0],
    ['', null],
  ])('saves the entered supply cost "%s" as %s', async (draft, expected) => {
    permissionsState.canWrite = true
    renderWithQueryClient(
      <SupplyCostCell
        channel={{ ...baseChannel, supply_cost_multiplier: 1.2 }}
      />
    )
    const input = screen.getByRole('textbox', { name: 'Supply cost' })
    expect(input).toHaveValue('1.200x')
    input.focus()
    fireEvent.change(input, { target: { value: draft } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() =>
      expect(updateChannelMock).toHaveBeenCalledWith(baseChannel.id, {
        supply_cost_multiplier: expected,
      })
    )
  })

  test('allows a missing cost to stay blank and rejects malformed input', () => {
    permissionsState.canWrite = true
    renderWithQueryClient(<SupplyCostCell channel={baseChannel} />)
    const input = screen.getByRole('textbox', { name: 'Supply cost' })
    expect(input).toHaveValue('')
    fireEvent.change(input, { target: { value: '-0.7x' } })
    fireEvent.blur(input)
    expect(input).toBeInvalid()
    expect(updateChannelMock).not.toHaveBeenCalled()
    fireEvent.keyDown(input, { key: 'Escape' })
    expect(input).toHaveValue('')
  })

  test('keeps the draft for retry when saving fails', async () => {
    permissionsState.canWrite = true
    updateChannelMock.mockRejectedValueOnce(new Error('Offline'))
    renderWithQueryClient(<SupplyCostCell channel={baseChannel} />)
    const input = screen.getByRole('textbox', { name: 'Supply cost' })
    fireEvent.change(input, { target: { value: '0.5' } })
    fireEvent.blur(input)
    await waitFor(() => expect(input).toBeEnabled())
    expect(input).toHaveValue('0.5')
    fireEvent.blur(input)
    await waitFor(() => expect(updateChannelMock).toHaveBeenCalledTimes(2))
  })

  test('shows zero read-only while tag totals have no channel cost editor', () => {
    renderWithQueryClient(
      <>
        <SupplyCostCell
          channel={{ ...baseChannel, supply_cost_multiplier: 0 }}
        />
        <SupplyCostCell channel={tagRow} />
      </>
    )
    expect(screen.getByText('0.000x')).toBeInTheDocument()
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
  })

  test('masks channel cost and usage even when the viewer can write', () => {
    permissionsState.canWrite = true
    permissionsState.sensitiveVisible = false
    renderWithQueryClient(
      <>
        <SupplyCostCell
          channel={{ ...baseChannel, supply_cost_multiplier: 0.7 }}
        />
        <UsedQuotaCell channel={baseChannel} />
      </>
    )
    expect(screen.getAllByText('••••')).toHaveLength(2)
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
  })
})
