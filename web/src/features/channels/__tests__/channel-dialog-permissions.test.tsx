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
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { useAuthStore } from '@/stores/auth-store'

import { UpstreamUpdateDialog } from '../components/dialogs/upstream-update-dialog'
import type { ChannelUpstreamUpdateState } from '../hooks/use-channel-upstream-updates'
import type { Channel } from '../types'

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (text: string) => text,
    i18n: { resolvedLanguage: 'en', language: 'en' },
  }),
}))

afterEach(() => {
  cleanup()
  useAuthStore.getState().auth.reset()
})

function makeUpstream(): ChannelUpstreamUpdateState {
  return {
    channel: { id: 1, name: 'Test Channel' } as Channel,
    showModal: true,
    previewVersion: 1,
    preferredTab: 'add',
    addModels: ['gpt-4o'],
    removeModels: [],
    detectLoading: false,
    detectError: null,
    applyLoading: false,
    applyError: null,
    result: null,
    closeModal: vi.fn(),
    detectChannelUpdates: vi.fn(),
    applyUpdates: vi.fn(),
  } as unknown as ChannelUpstreamUpdateState
}

describe('UpstreamUpdateDialog permission gating', () => {
  it('hides Review selected changes when admin only has channel:operate', () => {
    useAuthStore.getState().auth.setUser({
      id: 10,
      username: 'ops',
      role: 10,
      permissions: {
        admin_permissions: {
          channel: { read: true, operate: true },
        },
      },
    })
    render(<UpstreamUpdateDialog upstream={makeUpstream()} />)
    expect(screen.getByRole('button', { name: 'Refresh preview' })).toBeTruthy()
    expect(
      screen.queryByRole('button', { name: 'Review selected changes' })
    ).toBeNull()
  })

  it('hides Refresh preview when admin only has channel:write', () => {
    useAuthStore.getState().auth.setUser({
      id: 11,
      username: 'writer',
      role: 10,
      permissions: {
        admin_permissions: {
          channel: { read: true, write: true },
        },
      },
    })
    render(<UpstreamUpdateDialog upstream={makeUpstream()} />)
    expect(screen.queryByRole('button', { name: 'Refresh preview' })).toBeNull()
    expect(
      screen.getByRole('button', { name: 'Review selected changes' })
    ).toBeTruthy()
  })
})
