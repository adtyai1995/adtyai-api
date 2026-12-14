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
import {
  flexRender,
  getCoreRowModel,
  useReactTable,
} from '@tanstack/react-table'
import { cleanup, render, screen } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import { afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { CommonLogUserCell } from '../components/columns/common-log-cells'
import { useTaskLogsColumns } from '../components/columns/task-logs-columns'
import { CommonLogMobileCard } from '../components/common-log-mobile-card'
import {
  UsageLogsProvider,
  useUsageLogsContext,
} from '../components/usage-logs-provider'
import type { UsageLog } from '../data/schema'
import type { TaskLog } from '../types'

const i18n = createInstance().use(initReactI18next)
const originalAuth = useAuthStore.getState().auth
const log: UsageLog = {
  id: 1,
  user_id: 42,
  username: 'alice',
  created_at: 0,
  type: 2,
  content: '',
  token_name: '',
  model_name: '',
  quota: 0,
  prompt_tokens: 0,
  completion_tokens: 0,
  use_time: 0,
  is_stream: false,
  channel: 0,
  channel_name: '',
  token_id: 0,
  group: '',
  ip: '',
  other: '',
  request_id: '',
  upstream_request_id: '',
}
const task: TaskLog = {
  id: 2,
  user_id: 42,
  username: 'alice',
  platform: 'task-plugin',
  task_id: 'task-42',
  action: 'GENERATE',
  channel_id: 0,
  group: '',
  quota: 0,
  submit_time: 0,
  status: 'SUCCESS',
}

function setUserRead(read: boolean) {
  useAuthStore.getState().auth.setUser({
    id: 12,
    username: 'log-operator',
    role: 10,
    permissions: {
      admin_permissions: { adty_log: { read: true }, adty_user: { read } },
    },
  })
}

function TaskUserEntry() {
  const table = useReactTable({
    data: [task],
    columns: useTaskLogsColumns(true),
    getCoreRowModel: getCoreRowModel(),
  })
  const cell = table
    .getRowModel()
    .rows[0].getAllCells()
    .find((item) => item.column.id === 'user')
  if (!cell) throw new Error('Missing task user column')
  return <>{flexRender(cell.column.columnDef.cell, cell.getContext())}</>
}

function MobileUserEntry() {
  const table = useReactTable({
    data: [log],
    columns: [{ id: 'user', accessorKey: 'username' }],
    getCoreRowModel: getCoreRowModel(),
  })
  const cells = new Map(
    table
      .getRowModel()
      .rows[0].getAllCells()
      .map((cell) => [cell.column.id, cell])
  )
  return <CommonLogMobileCard log={log} cells={cells} />
}

function UserDetailsState() {
  const context = useUsageLogsContext()
  return (
    <output aria-label='User details state'>
      {context.userInfoDialogOpen
        ? `opened ${context.selectedUserId}`
        : 'closed'}
    </output>
  )
}

function renderEntry(kind: 'common' | 'task' | 'mobile') {
  let entry = <CommonLogUserCell log={log} />
  if (kind === 'task') entry = <TaskUserEntry />
  if (kind === 'mobile') entry = <MobileUserEntry />
  render(
    <I18nextProvider i18n={i18n}>
      <UsageLogsProvider>
        {entry}
        <UserDetailsState />
      </UsageLogsProvider>
    </I18nextProvider>
  )
}

beforeAll(async () => {
  await i18n.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} } },
  })
})

beforeEach(() => setUserRead(false))

afterEach(() => {
  cleanup()
  useAuthStore.setState({ auth: originalAuth })
})

describe('log user information entry permissions', () => {
  it.each(['common', 'task'] as const)(
    'keeps the %s log username readable but inert without user read permission',
    async (kind) => {
      renderEntry(kind)
      await userEvent.click(screen.getByText('alice'))
      expect(screen.getByLabelText('User details state')).toHaveTextContent(
        'closed'
      )
    }
  )

  it.each(['common', 'task'] as const)(
    'opens user information from the %s log when user read is granted',
    async (kind) => {
      setUserRead(true)
      renderEntry(kind)
      await userEvent.click(screen.getByRole('button', { name: /alice$/ }))
      expect(screen.getByLabelText('User details state')).toHaveTextContent(
        'opened 42'
      )
    }
  )

  it('keeps the mobile user information action inert without user read permission', async () => {
    renderEntry('mobile')
    await userEvent.click(screen.getByRole('button', { name: 'User: alice' }))
    const entry = screen.queryByRole('button', { name: 'User Information' })
    if (entry) await userEvent.click(entry)
    expect(screen.getByLabelText('User details state')).toHaveTextContent(
      'closed'
    )
  })

  it('opens user information from the mobile preview when user read is granted', async () => {
    setUserRead(true)
    renderEntry('mobile')
    await userEvent.click(screen.getByRole('button', { name: 'User: alice' }))
    await userEvent.click(
      screen.getByRole('button', { name: 'User Information' })
    )
    expect(screen.getByLabelText('User details state')).toHaveTextContent(
      'opened 42'
    )
  })
})
