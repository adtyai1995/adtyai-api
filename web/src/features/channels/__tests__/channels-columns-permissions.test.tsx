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
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import type { ReactElement } from 'react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'

import {
  BalanceCell,
  PriorityCell,
  UpstreamUpdateTags,
  WeightCell,
} from '../components/channel-column-cells'
import type { TagRow } from '../lib'
import type { Channel } from '../types'

const permissionsState = {
  canWrite: false,
  canOperate: false,
}

const openModalMock = vi.fn()
const setCurrentRowMock = vi.fn()
const updateChannelBalanceMock = vi.fn()
const getCodexUsageMock = vi.fn()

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
    sensitiveVisible: true,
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
    updateChannelBalance: (...args: unknown[]) =>
      updateChannelBalanceMock(...args),
    getCodexUsage: (...args: unknown[]) => getCodexUsageMock(...args),
  }
})

vi.mock('../components/dialogs/codex-usage-dialog', () => ({
  CodexUsageDialog: () => null,
}))

vi.mock('../components/dialogs/balance-query-dialog', () => ({
  BalanceQueryDialog: () => null,
}))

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

const codexChannel: Channel = {
  ...baseChannel,
  id: 202,
  type: 57,
  name: 'Codex Pool',
}

beforeEach(() => {
  permissionsState.canWrite = false
  permissionsState.canOperate = false
  openModalMock.mockReset()
  setCurrentRowMock.mockReset()
  updateChannelBalanceMock.mockReset()
  getCodexUsageMock.mockReset()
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

  test('blocks BalanceCell refresh and Codex usage queries when canOperate is false', () => {
    renderWithQueryClient(
      <div>
        <BalanceCell channel={baseChannel} />
        <BalanceCell channel={codexChannel} />
      </div>
    )

    fireEvent.click(screen.getByText('Account Info'))
    expect(getCodexUsageMock).not.toHaveBeenCalled()

    fireEvent.click(screen.getByText('$12.5'))
    expect(updateChannelBalanceMock).not.toHaveBeenCalled()
  })

  test('allows BalanceCell refresh and Codex usage queries when canOperate is true', () => {
    permissionsState.canOperate = true
    updateChannelBalanceMock.mockResolvedValue({ success: true, balance: 20 })
    getCodexUsageMock.mockResolvedValue({ success: true, data: {} })

    renderWithQueryClient(
      <div>
        <BalanceCell channel={baseChannel} />
        <BalanceCell channel={codexChannel} />
      </div>
    )

    fireEvent.click(screen.getByText('$12.5'))
    expect(updateChannelBalanceMock).toHaveBeenCalledWith(baseChannel.id)

    fireEvent.click(screen.getByText('Account Info'))
    expect(getCodexUsageMock).toHaveBeenCalledWith(codexChannel.id)
  })
})
