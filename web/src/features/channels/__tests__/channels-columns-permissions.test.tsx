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

import { api } from '@/lib/api'

import { ChannelCard } from '../components/channel-card'
import {
  ChannelSourceCell,
  SupplyCostCell,
  UsedQuotaCell,
  UpstreamUpdateTags,
} from '../components/channel-column-cells'
import { useChannelsColumns } from '../components/channels-columns'
import { DataTableBulkActions } from '../components/data-table-bulk-actions'
import {
  aggregateChannelsByTag,
  getChannelTableRowId,
  isTagAggregateRow,
  type TagRow,
} from '../lib'
import type { Channel } from '../types'

const permissionsState = {
  canWrite: false,
  canOperate: false,
  canBindTaskPlugin: false,
  sensitiveVisible: true,
}

const openModalMock = vi.fn()
const setCurrentRowMock = vi.fn()
const setOpenMock = vi.fn()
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
    canBindTaskPlugin: permissionsState.canBindTaskPlugin,
  }),
}))

vi.mock('../components/channels-provider', () => ({
  useChannels: () => ({
    sensitiveVisible: permissionsState.sensitiveVisible,
    setCurrentRow: setCurrentRowMock,
    setOpen: setOpenMock,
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
  channel_source: 'official_pool',
  supply_cost_multiplier: 0.7,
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
  permissionsState.canBindTaskPlugin = false
  openModalMock.mockReset()
  setCurrentRowMock.mockReset()
  setOpenMock.mockReset()
  permissionsState.sensitiveVisible = true
  updateChannelMock.mockReset()
  updateChannelMock.mockResolvedValue({ success: true })
})

afterEach(() => {
  vi.restoreAllMocks()
  cleanup()
})

describe('channels-columns permission gating (S10-P1-01)', () => {
  test('keeps source and cost read-only and disables UpstreamUpdateTags when canWrite is false', () => {
    renderWithQueryClient(
      <div>
        <ChannelSourceCell channel={baseChannel} />
        <SupplyCostCell channel={baseChannel} />
        <UpstreamUpdateTags channel={baseChannel} />
      </div>
    )

    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()

    fireEvent.click(screen.getByText('+1'))
    fireEvent.click(screen.getByText('-1'))
    expect(openModalMock).not.toHaveBeenCalled()
    expect(setCurrentRowMock).not.toHaveBeenCalled()
  })

  test('keeps source labels read-only and enables UpstreamUpdateTags click actions when canWrite is true', () => {
    permissionsState.canWrite = true
    renderWithQueryClient(
      <div>
        <ChannelSourceCell channel={baseChannel} />
        <UpstreamUpdateTags channel={baseChannel} />
      </div>
    )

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
    expect(headers).toContain('Channel source')
    expect(headers).toContain('Supply cost multiplier')
    expect(headers[headers.indexOf('Supply cost multiplier') + 1]).toBe('Used')
    expect(headers).not.toContain('Priority')
    expect(headers).not.toContain('Weight')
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
          ['channel_source', 'used_quota', 'supply_cost_multiplier'].includes(
            String(column.accessorKey)
          )
      )
      const table = useReactTable({
        data: [baseChannel],
        columns,
        getCoreRowModel: getCoreRowModel(),
      })
      return (
        <ChannelCard row={table.getRowModel().rows[0]} isSelected={false} />
      )
    }
    renderWithQueryClient(<CostCard />)
    expect(screen.getAllByRole('term').map((term) => term.textContent)).toEqual(
      ['Supply cost multiplier', 'Used', 'Response', 'Last Tested']
    )
    expect(
      screen.getByRole('textbox', { name: 'Supply cost multiplier' })
    ).toHaveValue('0.700x')
    expect(screen.getByText('Official / self-managed pool')).toBeInTheDocument()
  })

  test.each([
    ['0.700x', 0.7],
    ['0.8', 0.8],
    ['0', 0],
  ])('saves the entered supply cost "%s" as %s', async (draft, expected) => {
    permissionsState.canWrite = true
    renderWithQueryClient(
      <SupplyCostCell
        channel={{ ...baseChannel, supply_cost_multiplier: 1.2 }}
      />
    )
    const input = screen.getByRole('textbox', {
      name: 'Supply cost multiplier',
    })
    expect(input).toHaveValue('1.200x')
    input.focus()
    fireEvent.change(input, { target: { value: draft } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() =>
      expect(updateChannelMock).toHaveBeenCalledWith(baseChannel.id, {
        channel_source: baseChannel.channel_source,
        supply_cost_multiplier: expected,
      })
    )
  })

  test('requires a missing cost and rejects malformed inline input', () => {
    permissionsState.canWrite = true
    renderWithQueryClient(
      <SupplyCostCell
        channel={{ ...baseChannel, supply_cost_multiplier: null }}
      />
    )
    const input = screen.getByRole('textbox', {
      name: 'Supply cost multiplier',
    })
    expect(input).toHaveValue('')
    input.focus()
    fireEvent.blur(input)
    expect(input).toBeInvalid()
    expect(updateChannelMock).not.toHaveBeenCalled()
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
    const input = screen.getByRole('textbox', {
      name: 'Supply cost multiplier',
    })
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

const legacyChannel: Channel = {
  ...baseChannel,
  id: 102,
  channel_source: '',
  supply_cost_multiplier: null,
}

function SelectedTagChildren() {
  const table = useReactTable<Channel>({
    columns: [],
    data: aggregateChannelsByTag([baseChannel, legacyChannel]),
    getRowId: getChannelTableRowId,
    getSubRows: (row) => (isTagAggregateRow(row) ? row.children : undefined),
    getCoreRowModel: getCoreRowModel(),
    initialState: {
      rowSelection: { 'channel:101': true, 'channel:102': true },
    },
  })
  return <DataTableBulkActions table={table} />
}

describe('missing channel sources', () => {
  test('opens the existing editor before entering the cost of a legacy channel', () => {
    permissionsState.canWrite = true
    renderWithQueryClient(
      <>
        <ChannelSourceCell channel={legacyChannel} />
        <SupplyCostCell channel={legacyChannel} />
      </>
    )
    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Set channel source' }))
    expect(setCurrentRowMock).toHaveBeenCalledWith(legacyChannel)
    expect(setOpenMock).toHaveBeenCalledWith('update-channel')
  })

  test('blocks the bulk action without channel write permission', () => {
    renderWithQueryClient(<SelectedTagChildren />)
    const action = screen.getByRole('button', {
      name: 'Fill missing channel sources',
    })
    expect(action).toHaveAttribute('aria-disabled', 'true')
    fireEvent.click(action)
    expect(screen.queryByRole('alertdialog')).not.toBeInTheDocument()
  })

  test('requires an explicit source and posts only missing child IDs and the chosen source', async () => {
    permissionsState.canWrite = true
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue({ data: { success: true, data: 1 } })
    renderWithQueryClient(<SelectedTagChildren />)
    fireEvent.click(
      screen.getByRole('button', { name: 'Fill missing channel sources' })
    )
    const confirm = await screen.findByRole('button', {
      name: 'Set channel source',
    })
    expect(confirm).toBeDisabled()
    fireEvent.click(screen.getByRole('radio', { name: 'Upstream relay' }))
    expect(confirm).toBeEnabled()
    fireEvent.click(confirm)
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/channel/batch/source',
        {
          ids: [102],
          channel_source: 'upstream_relay',
        },
        expect.any(Object)
      )
    )
    await waitFor(() =>
      expect(screen.queryByRole('toolbar')).not.toBeInTheDocument()
    )
  })

  test('locks inline edits and UpstreamUpdateTags on plugin-bound type 60 channels without task_plugin:bind', () => {
    permissionsState.canWrite = true
    permissionsState.canBindTaskPlugin = false
    const pluginBoundNewApi: Channel = {
      ...baseChannel,
      id: 160,
      type: 60,
      channel_source: undefined,
      setting: JSON.stringify({ task_extend_plugin_keys: ['vidu'] }),
    }

    const { rerender } = renderWithQueryClient(
      <div>
        <ChannelSourceCell channel={pluginBoundNewApi} />
        <SupplyCostCell
          channel={{ ...pluginBoundNewApi, channel_source: 'official_pool' }}
        />
        <UpstreamUpdateTags channel={pluginBoundNewApi} />
      </div>
    )

    expect(screen.queryByRole('textbox')).not.toBeInTheDocument()
    expect(
      screen.queryByRole('button', { name: 'Set channel source' })
    ).not.toBeInTheDocument()
    fireEvent.click(screen.getByText('+1'))
    expect(openModalMock).not.toHaveBeenCalled()

    permissionsState.canBindTaskPlugin = true
    rerender(
      <QueryClientProvider
        client={
          new QueryClient({ defaultOptions: { queries: { retry: false } } })
        }
      >
        <div>
          <ChannelSourceCell channel={pluginBoundNewApi} />
          <SupplyCostCell
            channel={{ ...pluginBoundNewApi, channel_source: 'official_pool' }}
          />
          <UpstreamUpdateTags channel={pluginBoundNewApi} />
        </div>
      </QueryClientProvider>
    )

    expect(screen.getByRole('textbox')).toBeInTheDocument()
    expect(
      screen.getByRole('button', { name: 'Set channel source' })
    ).toBeInTheDocument()
    fireEvent.click(screen.getByText('+1'))
    expect(openModalMock).toHaveBeenCalledTimes(1)
  })
})
