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
import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { AxiosHeaders, type AxiosResponse } from 'axios'
import { createInstance } from 'i18next'
import { useState } from 'react'
import { I18nextProvider } from 'react-i18next'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { Button } from '@/components/ui/button'
import { api } from '@/lib/api'
import { useGroupDisplayStore } from '@/stores/adty-group-display-store'
import { useAuthStore } from '@/stores/auth-store'

import { ApiKeysMutateDrawer } from '../api-keys-mutate-drawer'
import { ApiKeysProvider } from '../api-keys-provider'

function response(data: unknown): AxiosResponse<unknown> {
  return {
    data,
    status: 200,
    statusText: 'OK',
    headers: {},
    config: { headers: new AxiosHeaders() },
  }
}

function pendingSave() {
  let resolve!: (value: AxiosResponse<unknown>) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<AxiosResponse<unknown>>((res, rej) => {
    resolve = res
    reject = rej
  })
  return { promise, resolve, reject }
}

function DrawerHarness(props: { initialGroup?: string }) {
  const [open, setOpen] = useState(true)
  return (
    <>
      <Button type='button' onClick={() => setOpen(true)}>
        Open API key drawer
      </Button>
      <ApiKeysMutateDrawer
        open={open}
        onOpenChange={setOpen}
        initialGroup={props.initialGroup}
      />
    </>
  )
}

describe('API key drawer', () => {
  const i18n = createInstance()
  let queryClient: QueryClient

  beforeEach(async () => {
    await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
    queryClient = new QueryClient({
      defaultOptions: { queries: { retry: false, gcTime: 0 } },
    })
    useAuthStore.getState().auth.setUser({
      id: 42,
      username: 'key-owner',
      role: 1,
    })
    useGroupDisplayStore.getState().setGroups([
      {
        id: 'default',
        names: { en: 'Default' },
        descs: {},
        usable: true,
        visible: true,
      },
    ])
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
    vi.spyOn(api, 'get').mockImplementation(async (url) => {
      if (url === '/api/user/models') {
        return response({ success: true, data: [] })
      }
      if (url === '/api/user/self/groups') {
        return response({
          success: true,
          data: { default: { desc: '', ratio: 1 } },
        })
      }
      throw new Error(`Unexpected GET ${url}`)
    })
  })

  afterEach(() => {
    cleanup()
    queryClient.clear()
    useAuthStore.getState().auth.reset()
    useGroupDisplayStore.getState().setGroups([])
    localStorage.clear()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  function renderDrawer(initialGroup?: string) {
    return render(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={queryClient}>
          <ApiKeysProvider>
            <DrawerHarness initialGroup={initialGroup} />
          </ApiKeysProvider>
        </QueryClientProvider>
      </I18nextProvider>
    )
  }

  it('requires an explicit choice when the linked group is no longer available', async () => {
    const user = userEvent.setup()
    const post = vi
      .spyOn(api, 'post')
      .mockResolvedValue(response({ success: true }))
    renderDrawer('retired')
    expect(
      await screen.findByText('Group retired is unavailable or unauthorized')
    ).toBeVisible()
    const save = screen.getByRole('button', { name: 'Save changes' })
    expect(save).toBeDisabled()
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'My key')
    const group = screen.getByRole('combobox', { name: /Group/ })
    expect(group).toHaveTextContent('Select a group')
    expect(group).toHaveAttribute('aria-invalid', 'true')
    await user.click(group)
    await user.click(await screen.findByRole('option', { name: /Default/ }))
    expect(screen.queryByText(/retired is unavailable/)).toBeNull()
    await user.click(save)
    await waitFor(() => expect(post).toHaveBeenCalledOnce())
    expect(post.mock.calls[0][1]).toMatchObject({ group: 'default' })
  })

  it('restores editing and saving after closing an aborted save and reopening the mounted drawer', async () => {
    const user = userEvent.setup()
    const save = pendingSave()
    const post = vi.spyOn(api, 'post').mockReturnValueOnce(save.promise)
    renderDrawer()
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
    )
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'First key')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(
      await screen.findByRole('button', { name: 'Saving...' })
    ).toBeDisabled()
    expect(
      screen.getByRole('textbox', { name: 'Name' }).closest('form')
    ).toHaveAttribute('inert')
    const signal = post.mock.calls[0][2]?.signal
    expect(signal?.aborted).toBe(false)

    await user.click(screen.getAllByRole('button', { name: 'Close' })[0])
    expect(signal?.aborted).toBe(true)
    await act(async () => {
      save.reject(new DOMException('Save canceled', 'AbortError'))
    })
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await user.click(
      screen.getByRole('button', { name: 'Open API key drawer' })
    )

    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
    )
    const name = screen.getByRole('textbox', { name: 'Name' })
    expect(name.closest('form')).not.toHaveAttribute('inert')
    await user.type(name, 'Reopened key')
    expect(name).toHaveValue('Reopened key')
  })

  it('keeps a reopened drawer locked for its new save when the canceled request finishes late', async () => {
    const user = userEvent.setup()
    const oldSave = pendingSave()
    const newSave = pendingSave()
    const post = vi
      .spyOn(api, 'post')
      .mockReturnValueOnce(oldSave.promise)
      .mockReturnValueOnce(newSave.promise)
    renderDrawer()
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
    )
    await user.type(
      screen.getByRole('textbox', { name: 'Name' }),
      'Canceled key'
    )
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(
      await screen.findByRole('button', { name: 'Saving...' })
    ).toBeDisabled()
    await user.click(screen.getAllByRole('button', { name: 'Close' })[0])
    expect(post.mock.calls[0][2]?.signal?.aborted).toBe(true)
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
    await user.click(
      screen.getByRole('button', { name: 'Open API key drawer' })
    )
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Save changes' })).toBeEnabled()
    )
    await user.type(screen.getByRole('textbox', { name: 'Name' }), 'New key')
    await user.click(screen.getByRole('button', { name: 'Save changes' }))
    expect(
      await screen.findByRole('button', { name: 'Saving...' })
    ).toBeDisabled()

    await act(async () => {
      oldSave.resolve(response({ success: true }))
    })

    expect(screen.getByRole('dialog')).toBeInTheDocument()
    expect(screen.getByRole('button', { name: 'Saving...' })).toBeDisabled()
    expect(
      screen.getByRole('textbox', { name: 'Name' }).closest('form')
    ).toHaveAttribute('inert')
    expect(post.mock.calls[1][2]?.signal?.aborted).toBe(false)

    await act(async () => {
      newSave.resolve(response({ success: true }))
    })
    await waitFor(() =>
      expect(screen.queryByRole('dialog')).not.toBeInTheDocument()
    )
  })
})
