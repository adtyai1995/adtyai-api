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
  act,
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from '@testing-library/react'
import userEvent from '@testing-library/user-event'
import { createInstance } from 'i18next'
import type { ReactElement } from 'react'
import { I18nextProvider, initReactI18next } from 'react-i18next'
import {
  afterEach,
  beforeAll,
  beforeEach,
  describe,
  expect,
  it,
  vi,
} from 'vitest'

import * as verification from '@/features/auth/secure-verification'
import { api } from '@/lib/api'
import { useAuthStore } from '@/stores/auth-store'

import * as modelApi from '../api'
import { DataTableBulkActions } from '../components/data-table-bulk-actions'
import { DataTableRowActions } from '../components/data-table-row-actions'
import { ModelDeleteDialog } from '../components/dialogs/model-delete-dialog'
import { SyncWizardDialog } from '../components/dialogs/sync-wizard-dialog'
import { ModelMutateDrawer } from '../components/drawers/model-mutate-drawer'
import { ModelsProvider } from '../components/models-provider'
import type { Model } from '../types'

const i18n = createInstance().use(initReactI18next)
const originalAuth = useAuthStore.getState().auth
const clients: QueryClient[] = []
const visibleModel: Model = {
  id: 7,
  model_name: 'catalog-model',
  status: 1,
  name_rule: 0,
  sync_official: 1,
  created_time: 0,
  updated_time: 0,
}

function setModelPermissions(permissions: {
  write?: boolean
  delete?: boolean
  create?: boolean
}) {
  useAuthStore.getState().auth.setUser({
    id: 12,
    username: 'model-operator',
    role: 10,
    permissions: {
      admin_permissions: { adty_model: { read: true, ...permissions } },
    },
  })
}

function renderSubject(subject: ReactElement) {
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  clients.push(client)
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ModelsProvider>{subject}</ModelsProvider>
      </QueryClientProvider>
    </I18nextProvider>
  )
}

function ModelActions(props: { model: Model; bulk?: boolean }) {
  const table = useReactTable({
    data: [props.model],
    columns: [{ accessorKey: 'model_name' }],
    initialState: { rowSelection: { '0': true } },
    getCoreRowModel: getCoreRowModel(),
  })
  return props.bulk ? (
    <DataTableBulkActions table={table} />
  ) : (
    <DataTableRowActions row={table.getRowModel().rows[0]} />
  )
}

async function renderDrawer(model: Model = visibleModel) {
  vi.mocked(modelApi.getModel).mockResolvedValue({ success: true, data: model })
  renderSubject(
    <ModelMutateDrawer open currentRow={model} onOpenChange={() => {}} />
  )
  return screen.findByRole('textbox', { name: /^Model Name\b/ })
}

beforeAll(async () => {
  await i18n.init({
    lng: 'en',
    fallbackLng: 'en',
    resources: { en: { translation: {} } },
  })
})

beforeEach(() => {
  setModelPermissions({ write: true })
  vi.spyOn(modelApi, 'updateModelStatus').mockResolvedValue({ success: true })
  vi.spyOn(modelApi, 'getModel').mockResolvedValue({
    success: true,
    data: visibleModel,
  })
  vi.spyOn(modelApi, 'getVendors').mockResolvedValue({
    success: true,
    data: { items: [], total: 0, page: 1, page_size: 1000 },
  })
  vi.spyOn(modelApi, 'updateModel').mockResolvedValue({
    success: true,
    data: visibleModel,
  })
  vi.spyOn(modelApi, 'createModel').mockResolvedValue({
    success: true,
    data: visibleModel,
  })
})

afterEach(() => {
  cleanup()
  clients.splice(0).forEach((client) => client.clear())
  useAuthStore.setState({ auth: originalAuth })
  vi.restoreAllMocks()
})

describe('model visibility action permissions', () => {
  it('disables single-row hiding without delete while retaining metadata editing', async () => {
    renderSubject(<ModelActions model={visibleModel} />)
    expect(screen.getByRole('button', { name: 'Edit' })).toBeEnabled()
    await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
    expect(
      await screen.findByRole('menuitem', { name: 'Hide from model square' })
    ).toHaveAttribute('aria-disabled', 'true')
  })

  it('allows single-row showing with write and no delete permission', async () => {
    renderSubject(<ModelActions model={{ ...visibleModel, status: 0 }} />)
    await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
    await userEvent.click(
      await screen.findByRole('menuitem', { name: 'Show in model square' })
    )
    await waitFor(() =>
      expect(modelApi.updateModelStatus).toHaveBeenCalledWith(7, 1)
    )
  })

  it('disables bulk hiding without delete while keeping bulk showing enabled', () => {
    renderSubject(<ModelActions model={visibleModel} bulk />)
    expect(
      screen.getByRole('button', {
        name: 'Hide selected models from model square',
      })
    ).toBeDisabled()
    expect(
      screen.getByRole('button', {
        name: 'Show selected models in model square',
      })
    ).toBeEnabled()
  })

  it.each([false, true])(
    'blocks a stale %s bulk hide action after delete permission is revoked',
    async (bulk) => {
      setModelPermissions({ write: true, delete: true })
      renderSubject(<ModelActions model={visibleModel} bulk={bulk} />)
      if (!bulk) {
        await userEvent.click(screen.getByRole('button', { name: 'Open menu' }))
      }
      const action = bulk
        ? screen.getByRole('button', {
            name: 'Hide selected models from model square',
          })
        : await screen.findByRole('menuitem', {
            name: 'Hide from model square',
          })
      act(() => {
        setModelPermissions({ write: true })
        fireEvent.click(action)
      })
      expect(modelApi.updateModelStatus).not.toHaveBeenCalled()
    }
  )
})

describe('model metadata drawer permissions', () => {
  it('blocks metadata names longer than the backend 128-character limit', async () => {
    setModelPermissions({ create: true })
    const modelName = await renderDrawer({ ...visibleModel, id: 0 })
    fireEvent.change(modelName, {
      target: { value: 'm'.repeat(129) },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Save metadata' }))
    expect(
      await screen.findByText('Model name must not exceed 128 characters')
    ).toBeVisible()
    expect(modelName).toHaveAttribute('aria-invalid', 'true')
    expect(modelApi.createModel).not.toHaveBeenCalled()
  })

  it('blocks model icons longer than the backend 128-character limit', async () => {
    setModelPermissions({ create: true })
    await renderDrawer({ ...visibleModel, id: 0 })
    await userEvent.click(
      screen.getByRole('button', { name: 'Custom model icon' })
    )
    const iconInput = screen.getByPlaceholderText(
      'Search icons or enter an icon key'
    )
    await userEvent.type(iconInput, 'i'.repeat(129))
    await userEvent.keyboard('{Enter}')
    expect(iconInput).toHaveValue('i'.repeat(129))
    await userEvent.click(screen.getByRole('button', { name: 'Save metadata' }))
    expect(
      await screen.findByText('Model icon must not exceed 128 characters')
    ).toBeVisible()
    expect(modelApi.createModel).not.toHaveBeenCalled()
  })

  it('blocks serialized model tags longer than the backend 255-character limit', async () => {
    setModelPermissions({ create: true })
    await renderDrawer({ ...visibleModel, id: 0 })
    const tagsInput = screen.getByPlaceholderText('Add tags...')
    for (const tag of ['a'.repeat(127), 'b'.repeat(128)]) {
      fireEvent.change(tagsInput, { target: { value: tag } })
      fireEvent.keyDown(tagsInput, { key: 'Enter' })
      expect(screen.getByText(tag)).toBeVisible()
    }
    await userEvent.click(screen.getByRole('button', { name: 'Save metadata' }))
    expect(
      await screen.findByText('Model tags must not exceed 255 characters')
    ).toBeVisible()
    expect(modelApi.createModel).not.toHaveBeenCalled()
  })

  it('prevents turning a visible model off without delete permission', async () => {
    await renderDrawer()
    const visibility = screen.getByRole('switch', {
      name: 'Model square visibility',
    })
    expect(visibility).toHaveAttribute('aria-disabled', 'true')
    await userEvent.click(visibility)
    expect(visibility).toHaveAttribute('aria-checked', 'true')
    expect(screen.getByRole('button', { name: 'Save metadata' })).toBeEnabled()
  })

  it.each(['name', 'rule'] as const)(
    'prevents saving a hidden model after its %s changes without delete permission',
    async (field) => {
      const name = await renderDrawer({ ...visibleModel, status: 0 })
      if (field === 'name') {
        fireEvent.change(name, { target: { value: 'another-model' } })
      } else {
        await userEvent.click(screen.getAllByRole('radio')[1])
      }
      expect(
        screen.getByRole('button', { name: 'Save metadata' })
      ).toBeDisabled()
    }
  )

  it('allows ordinary edits of an existing hidden model with write alone', async () => {
    await renderDrawer({ ...visibleModel, status: 0 })
    fireEvent.change(screen.getByRole('textbox', { name: 'Description' }), {
      target: { value: 'Updated description' },
    })
    await userEvent.click(screen.getByRole('button', { name: 'Save metadata' }))
    await waitFor(() =>
      expect(modelApi.updateModel).toHaveBeenCalledWith(
        expect.objectContaining({
          id: 7,
          description: 'Updated description',
          status: 0,
        })
      )
    )
  })

  it('rechecks delete permission in the mutation before submitting a hidden draft', async () => {
    setModelPermissions({ write: true, delete: true })
    const name = await renderDrawer()
    await userEvent.click(
      screen.getByRole('switch', { name: 'Model square visibility' })
    )
    act(() => {
      setModelPermissions({ write: true })
      const form = name.closest('form')
      if (!form) throw new Error('Missing model metadata form')
      fireEvent.submit(form)
    })
    expect(await screen.findByRole('alert')).toHaveTextContent(
      'No permission to perform this action'
    )
    expect(modelApi.updateModel).not.toHaveBeenCalled()
  })

  it('allows creating metadata with create permission alone', async () => {
    setModelPermissions({ create: true })
    await renderDrawer({ ...visibleModel, id: 0 })
    await userEvent.click(screen.getByRole('button', { name: 'Save metadata' }))
    await waitFor(() =>
      expect(modelApi.createModel).toHaveBeenCalledWith(
        expect.objectContaining({ model_name: 'catalog-model', status: 1 })
      )
    )
  })
})

describe('metadata sync language options', () => {
  beforeEach(() => {
    vi.stubGlobal('matchMedia', (query: string) => ({
      matches: false,
      media: query,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }))
  })

  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('does not offer a metadata language rejected by the sync endpoint', () => {
    renderSubject(<SyncWizardDialog open onOpenChange={() => {}} />)
    fireEvent.click(screen.getByRole('combobox', { name: 'Metadata language' }))
    expect(
      screen.queryByRole('option', { name: 'Japanese' })
    ).not.toBeInTheDocument()
    expect(screen.getByRole('option', { name: 'Chinese' })).toBeVisible()
    expect(screen.getByRole('option', { name: 'English' })).toBeVisible()
  })
})

describe('model pricing deletion verification', () => {
  function mockVerification(cancelled = false) {
    const requestVerification = vi
      .fn()
      .mockResolvedValue(
        cancelled ? null : { proof_token: 'synthetic-pricing-delete-proof' }
      )
    vi.spyOn(verification, 'useSecureVerification').mockReturnValue({
      requestVerification,
      requestLoginVerification: vi.fn(),
      cancel: vi.fn(),
      isActive: false,
      dialogProps: {
        state: { phase: 'idle' },
        onCancel: vi.fn(),
        onRetry: vi.fn(),
        onInputChange: vi.fn(),
        onVerify: vi.fn(),
      },
    })
    useAuthStore.getState().auth.setUser({
      id: 1,
      username: 'synthetic-root',
      role: 100,
    })
    return requestVerification
  }

  it.each([false, true])(
    'verifies the exact %s model selection before deleting prices',
    async (bulk) => {
      const requestVerification = mockVerification()
      const remove = vi.spyOn(api, 'delete').mockResolvedValue({
        data: {
          success: true,
          data: { deleted_count: 1, updated_channels: 0 },
        },
      })
      const removeMany = vi.spyOn(api, 'post').mockResolvedValue({
        data: {
          success: true,
          data: { deleted_count: 2, updated_channels: 0 },
        },
      })
      const models = bulk
        ? [visibleModel, { ...visibleModel, id: 8, model_name: 'second-model' }]
        : [visibleModel]
      renderSubject(<ModelDeleteDialog models={models} onClose={() => {}} />)
      await userEvent.click(
        screen.getByRole('checkbox', { name: 'Also remove pricing' })
      )
      await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
      await waitFor(() =>
        expect(requestVerification).toHaveBeenCalledWith(
          expect.objectContaining({
            scope: 'adty.admin.pricing_policy',
            context: {
              action: 'model_pricing_delete',
              model_ids: models.map((item) => item.id),
              remove_from_channels: false,
            },
          })
        )
      )
      if (bulk) {
        expect(removeMany).toHaveBeenCalledWith(
          '/api/models/delete',
          expect.objectContaining({ remove_pricing: true }),
          expect.objectContaining({
            headers: { 'X-Security-Proof': 'synthetic-pricing-delete-proof' },
          })
        )
      } else {
        expect(remove).toHaveBeenCalledWith(
          '/api/models/7',
          expect.objectContaining({
            headers: { 'X-Security-Proof': 'synthetic-pricing-delete-proof' },
            params: expect.objectContaining({ remove_pricing: true }),
          })
        )
      }
    }
  )

  it('keeps the selection when verification is cancelled', async () => {
    const requestVerification = mockVerification(true)
    const remove = vi.spyOn(api, 'delete').mockResolvedValue({
      data: {
        success: true,
        data: { deleted_count: 1, updated_channels: 0 },
      },
    })
    const close = vi.fn()
    renderSubject(<ModelDeleteDialog models={[visibleModel]} onClose={close} />)
    await userEvent.click(
      screen.getByRole('checkbox', { name: 'Also remove pricing' })
    )
    await userEvent.click(screen.getByRole('button', { name: 'Delete' }))
    await waitFor(() => expect(requestVerification).toHaveBeenCalled())
    expect(remove).not.toHaveBeenCalled()
    expect(close).not.toHaveBeenCalled()
  })
})
