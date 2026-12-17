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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
  within,
} from '@testing-library/react'
import { createInstance } from 'i18next'
import type { ReactNode } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { TooltipProvider } from '@/components/ui/tooltip'
import type { SystemTask } from '@/features/system-settings/types'
import { createI18nOptions } from '@/i18n/init-options'
import en from '@/i18n/locales/en.json'
import zhConsole from '@/i18n/locales/zh-console.json'
import zh from '@/i18n/locales/zh.json'
import { api } from '@/lib/api'

import { SystemInstancesList } from '../components/system-instances-table'
import { SystemTaskHistory } from '../components/system-task-history'
import { SystemTasksTable } from '../components/system-tasks-table'
import type { SystemInstance } from '../types'

const tasks: SystemTask[] = [
  {
    id: 1,
    task_id: 'settlement-1',
    type: 'hourly_settlement',
    status: 'succeeded',
    created_at: 1_750_000_000,
    updated_at: 1_750_000_000,
  },
  {
    id: 2,
    task_id: 'retention-1',
    type: 'data_retention_cleanup',
    status: 'succeeded',
    created_at: 1_750_000_000,
    updated_at: 1_750_000_000,
  },
]

const instances: SystemInstance[] = [
  {
    node_name: 'scheduler-node',
    status: 'online',
    stale_after_seconds: 60,
    started_at: 1_750_000_000,
    last_seen_at: 1_750_000_000,
    info: { role: { is_master: true } },
  },
  {
    node_name: 'relay-node',
    status: 'online',
    stale_after_seconds: 60,
    started_at: 1_750_000_000,
    last_seen_at: 1_750_000_000,
    info: { role: { is_master: false } },
  },
]

describe('system instance and task labels', () => {
  let i18n: ReturnType<typeof createInstance>
  let client: QueryClient

  beforeEach(async () => {
    i18n = createInstance()
    await i18n.init(
      createI18nOptions('zhCN', {
        en,
        zhCN: { translation: { ...zh.translation, ...zhConsole.translation } },
      })
    )
    client = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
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
  })

  afterEach(() => {
    cleanup()
    client.clear()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  function mount(ui: ReactNode) {
    return render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <TooltipProvider>{ui}</TooltipProvider>
        </QueryClientProvider>
      </I18nextProvider>
    )
  }

  it('shows both node roles in Chinese and updates them when switching to English', async () => {
    mount(
      <SystemInstancesList
        instances={instances}
        deletingNodeName={null}
        isDeletingInstance={false}
        onDeleteStaleInstance={vi.fn()}
      />
    )

    const masterRow = screen.getByRole('row', { name: /scheduler-node/ })
    const workerRow = screen.getByRole('row', { name: /relay-node/ })
    expect(within(masterRow).getByText('主实例')).toBeTruthy()
    expect(within(workerRow).getByText('工作实例')).toBeTruthy()

    await act(async () => {
      await i18n.changeLanguage('en')
    })
    expect(within(masterRow).getByText('master')).toBeTruthy()
    expect(within(workerRow).getByText('worker')).toBeTruthy()
    expect(screen.queryByRole('columnheader', { name: 'Version' })).toBeNull()
    expect(screen.queryByText('v0.0.0')).toBeNull()
  })

  it('shows translated settlement and retention task names and updates them on language changes', async () => {
    mount(<SystemTasksTable tasks={tasks} />)

    expect(screen.getByText('小时结算')).toBeTruthy()
    expect(screen.getByText('数据保留清理')).toBeTruthy()

    await act(async () => {
      await i18n.changeLanguage('en')
    })
    expect(screen.getByText('Hourly settlement')).toBeTruthy()
    expect(screen.getByText('Data retention cleanup')).toBeTruthy()
  })

  it.each([
    ['hourly_settlement', '小时结算'],
    ['data_retention_cleanup', '数据保留清理'],
  ])(
    'offers the translated %s history filter and sends the backend type when selected',
    async (type, label) => {
      const get = vi.spyOn(api, 'get').mockResolvedValue({
        data: { success: true, message: '', data: tasks, total: 2 },
      })
      mount(<SystemTaskHistory activeRefreshAt={0} />)
      const filter = screen.getByRole('combobox', { name: '类型' })
      const option = within(filter).getByRole('option', { name: label })
      expect((option as HTMLOptionElement).value).toBe(type)
      const table = await screen.findByRole('table')
      expect(within(table).getByText(label)).toBeTruthy()

      fireEvent.change(filter, { target: { value: type } })

      await waitFor(() =>
        expect(get).toHaveBeenLastCalledWith('/api/system-task/list', {
          params: { limit: 20, type, status: '', scope: 'history', offset: 0 },
        })
      )
      expect((filter as HTMLSelectElement).value).toBe(type)
    }
  )
})
