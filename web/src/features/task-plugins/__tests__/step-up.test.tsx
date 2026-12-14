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
import { toast } from 'sonner'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { createI18nOptions } from '@/i18n/init-options'
import { api } from '@/lib/api'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import {
  MarketplaceInstallDialog,
  type MarketplaceInstallTarget,
} from '../components/marketplace-install-dialog'
import { MarketplacePanel } from '../components/marketplace-panel'
import { MarketplaceSourcesDialog } from '../components/marketplace-sources-dialog'
import { PluginDetailSheet } from '../components/plugin-detail-sheet'
import { UploadDialog } from '../components/upload-dialog'
import { sha256Hex } from '../lib/sha256'
import type { TaskPluginDetail, TaskPluginListItem } from '../types'

const {
  requestVerificationMock,
  uploadTaskPluginMock,
  installMarketplacePluginMock,
  activateTaskPluginMock,
  dryRunTaskPluginMock,
  listMarketplaceSourcesMock,
  updateMarketplaceSourcesMock,
  getTaskPluginMock,
  getTaskPluginVersionsMock,
  fetchPluginSourceTextMock,
  computeSourceSha256Mock,
} = vi.hoisted(() => ({
  requestVerificationMock: vi.fn(),
  uploadTaskPluginMock: vi.fn(),
  installMarketplacePluginMock: vi.fn(),
  activateTaskPluginMock: vi.fn(),
  dryRunTaskPluginMock: vi.fn(),
  listMarketplaceSourcesMock: vi.fn(),
  updateMarketplaceSourcesMock: vi.fn(),
  getTaskPluginMock: vi.fn(),
  getTaskPluginVersionsMock: vi.fn(),
  fetchPluginSourceTextMock: vi.fn(),
  computeSourceSha256Mock: vi.fn(),
}))

vi.mock('@/features/auth/secure-verification', () => ({
  useSecureVerification: () => ({
    requestVerification: (...args: unknown[]) =>
      requestVerificationMock(...args),
    isActive: false,
    dialogProps: {
      state: { phase: 'idle' },
      onCancel: vi.fn(),
      onRetry: vi.fn(),
      onInputChange: vi.fn(),
      onVerify: vi.fn(),
    },
  }),
  SecureVerificationDialog: () => null,
}))

vi.mock('@/components/ai-elements/code-block', () => ({
  CodeBlock: (props: { code: string }) => <pre>{props.code}</pre>,
  CodeBlockEditor: (props: {
    ariaLabel?: string
    value: string
    onChange: (value: string) => void
  }) => (
    <textarea
      aria-label={props.ariaLabel}
      value={props.value}
      onChange={(event) => props.onChange(event.target.value)}
    />
  ),
}))

vi.mock('../components/javascript-viewer', () => ({
  JavaScriptViewer: (props: { value: string }) => <pre>{props.value}</pre>,
}))

vi.mock('../api', async () => {
  const actual = await vi.importActual<typeof import('../api')>('../api')
  return {
    ...actual,
    uploadTaskPlugin: (...args: unknown[]) => uploadTaskPluginMock(...args),
    installMarketplacePlugin: (...args: unknown[]) =>
      installMarketplacePluginMock(...args),
    activateTaskPlugin: (...args: unknown[]) => activateTaskPluginMock(...args),
    dryRunTaskPlugin: (...args: unknown[]) => dryRunTaskPluginMock(...args),
    listMarketplaceSources: (...args: unknown[]) =>
      listMarketplaceSourcesMock(...args),
    updateMarketplaceSources: (...args: unknown[]) =>
      updateMarketplaceSourcesMock(...args),
    getTaskPlugin: (...args: unknown[]) => getTaskPluginMock(...args),
    getTaskPluginVersions: (...args: unknown[]) =>
      getTaskPluginVersionsMock(...args),
  }
})

vi.mock('../lib/plugin-url', async () => {
  const actual =
    await vi.importActual<typeof import('../lib/plugin-url')>(
      '../lib/plugin-url'
    )
  return {
    ...actual,
    fetchPluginSourceText: (...args: unknown[]) =>
      fetchPluginSourceTextMock(...args),
    computeSourceSha256: (...args: unknown[]) =>
      computeSourceSha256Mock(...args),
  }
})

vi.mock('sonner', () => ({
  toast: { success: vi.fn(), error: vi.fn(), warning: vi.fn() },
}))

const i18n = createInstance()
await i18n.init(
  createI18nOptions('en', {
    en: {
      translation: {
        'Acme: Plugins': 'Translated colon label',
        'Acme.Plugins': 'Translated dotted label',
        'Acme $t(Example)': 'Translated $t(Example)',
        'Acme {{x}}': 'Translated {{x}}',
        Example: 'example',
      },
    },
  })
)

function renderWithQuery(ui: ReactNode) {
  const qc = new QueryClient({
    defaultOptions: { queries: { retry: false }, mutations: { retry: false } },
  })
  return render(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={qc}>{ui}</QueryClientProvider>
    </I18nextProvider>
  )
}

const sampleDetail: TaskPluginDetail = {
  plugin: {
    id: 1,
    key: 'demo-plugin',
    api_version: 1,
    version: '1.2.0',
    source: 'export default {}',
    source_hash: 'abc',
    enabled: true,
    active: false,
    remark: 'test release',
    created_at: 1_750_000_000,
  },
  meta: {
    key: 'demo-plugin',
    apiVersion: 1,
    name: 'Demo Plugin',
    version: '1.2.0',
    author: { name: 'ADTY' },
    models: ['demo-model'],
    fetchMode: 'poll',
  },
  source: 'export default {}',
  layer: 'override',
}

const SAMPLE_SOURCE_SHA256 =
  '9aeb8d59b4d483ca6298e9a450fbf37dfd2b4c63990135ab1d040d76314087ec'

const pendingRuntimeSync = {
  committed: true,
  recovery_required: true,
  post_commit_warnings: ['runtime_sync_failed'],
}

describe('Task plugin step-up verification (task_plugin.write)', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    useAuthStore.setState((prev) => ({
      ...prev,
      auth: {
        ...prev.auth,
        user: {
          id: 1,
          username: 'root',
          role: ROLE.SUPER_ADMIN,
        } as never,
      },
    }))
  })

  afterEach(() => {
    cleanup()
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('renders configured marketplace source names verbatim', async () => {
    const names = [
      'Acme: Plugins',
      'Acme.Plugins',
      'Acme $t(Example)',
      'Acme {{x}}',
    ]
    listMarketplaceSourcesMock.mockResolvedValueOnce(
      names.map((name, index) => ({
        name,
        index_url: `https://plugins.example.com/${index}/index.json`,
      }))
    )
    vi.spyOn(api, 'get').mockResolvedValue({
      data: { success: true, data: [] },
    })
    vi.stubGlobal(
      'fetch',
      vi.fn(async () =>
        Response.json({ indexVersion: 1, name: 'Test index', plugins: [] })
      )
    )
    renderWithQuery(<MarketplacePanel />)

    const sourcePicker = await screen.findByLabelText('Marketplace sources')
    const sourceNames = within(sourcePicker)
      .getAllByRole('button')
      .map((button) => button.textContent)
    expect(sourceNames).toEqual(names)
  })

  it('preserves committed runtime warnings alongside plugin metadata and rejects preflight errors', async () => {
    const { uploadTaskPlugin, deleteTaskPluginVersion } =
      await vi.importActual<typeof import('../api')>('../api')
    vi.spyOn(api, 'post')
      .mockResolvedValueOnce({
        data: { success: true, data: sampleDetail, ...pendingRuntimeSync },
      })
      .mockResolvedValueOnce({
        data: { success: false, message: 'Plugin routing conflict' },
      })
    vi.spyOn(api, 'delete').mockResolvedValueOnce({
      data: { success: true, data: null, ...pendingRuntimeSync },
    })

    await expect(
      uploadTaskPlugin(sampleDetail.source, '', undefined, 'proof-upload')
    ).resolves.toMatchObject({ ...sampleDetail, ...pendingRuntimeSync })
    await expect(
      uploadTaskPlugin(sampleDetail.source, '', undefined, 'proof-rejected')
    ).rejects.toThrow('Plugin routing conflict')
    await expect(
      deleteTaskPluginVersion('demo-plugin', '1.2.0', false, 'proof-delete')
    ).resolves.toMatchObject(pendingRuntimeSync)
  })

  it('keeps a committed upload visible and refreshes plugin data when runtime sync is pending', async () => {
    const { uploadTaskPlugin } =
      await vi.importActual<typeof import('../api')>('../api')
    uploadTaskPluginMock.mockImplementationOnce(uploadTaskPlugin)
    const post = vi.spyOn(api, 'post').mockResolvedValueOnce({
      data: { success: true, data: sampleDetail, ...pendingRuntimeSync },
    })
    const invalidate = vi.spyOn(QueryClient.prototype, 'invalidateQueries')
    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-upload',
    })
    renderWithQuery(<UploadDialog open onOpenChange={vi.fn()} />)

    fireEvent.change(screen.getByLabelText('Plugin source'), {
      target: { value: sampleDetail.source },
    })
    fireEvent.click(screen.getByRole('button', { name: 'Upload' }))

    await screen.findByText('Demo Plugin (demo-plugin) · v1.2.0')
    expect(post).toHaveBeenCalledTimes(1)
    expect(invalidate).toHaveBeenCalledWith({ queryKey: ['task-plugins'] })
    expect(toast.warning).toHaveBeenCalledWith(
      'Plugin changes were saved, but runtime synchronization is pending. Refresh again shortly.'
    )
    expect(screen.queryByText('The gateway rejected this plugin')).toBeNull()
  })

  it('computes identical SHA-256 hex with or without crypto.subtle', async () => {
    expect(await sha256Hex('export default {}')).toBe(SAMPLE_SOURCE_SHA256)
    const origCrypto = globalThis.crypto
    vi.stubGlobal('crypto', undefined)
    try {
      expect(await sha256Hex('export default {}')).toBe(SAMPLE_SOURCE_SHA256)
    } finally {
      vi.stubGlobal('crypto', origCrypto)
    }
  })

  it.each([
    ['pasted ASCII', 'a'.repeat(8 * 1024 * 1024 + 1)],
    ['edited multibyte', '中'.repeat(Math.floor((8 * 1024 * 1024) / 3) + 1)],
  ])(
    'blocks %s source above 8 MiB before verification and allows a corrected upload',
    async (_name, oversizedSource) => {
      requestVerificationMock.mockResolvedValueOnce({
        proof_token: 'proof-corrected-source',
      })
      uploadTaskPluginMock.mockResolvedValueOnce(sampleDetail)
      renderWithQuery(<UploadDialog open onOpenChange={vi.fn()} />)

      const sourceInput = screen.getByLabelText('Plugin source')
      fireEvent.change(sourceInput, { target: { value: oversizedSource } })
      const uploadButton = screen.getByRole('button', { name: 'Upload' })

      expect((uploadButton as HTMLButtonElement).disabled).toBe(true)
      expect(
        Boolean(screen.queryByText('Plugin source exceeds the 8 MiB limit.'))
      ).toBe(true)
      fireEvent.click(uploadButton)
      expect(requestVerificationMock).not.toHaveBeenCalled()
      expect(uploadTaskPluginMock).not.toHaveBeenCalled()

      fireEvent.change(sourceInput, { target: { value: sampleDetail.source } })
      expect((uploadButton as HTMLButtonElement).disabled).toBe(false)
      expect(
        screen.queryByText('Plugin source exceeds the 8 MiB limit.')
      ).toBeNull()
      fireEvent.click(uploadButton)

      await screen.findByText('Demo Plugin (demo-plugin) · v1.2.0')
      expect(uploadTaskPluginMock).toHaveBeenCalledWith(
        sampleDetail.source,
        '',
        '',
        'proof-corrected-source'
      )
    }
  )

  it('requires task_plugin.write for upload and activate in UploadDialog and preserves state on cancel', async () => {
    requestVerificationMock.mockResolvedValueOnce(null)
    renderWithQuery(<UploadDialog open onOpenChange={vi.fn()} />)

    const sourceInput = screen.getByLabelText('Plugin source')
    fireEvent.change(sourceInput, { target: { value: 'export default {}' } })
    const remarkInput = screen.getByLabelText('Remark')
    fireEvent.change(remarkInput, { target: { value: 'v1.2.0 note' } })

    const uploadBtn = screen.getByRole('button', { name: 'Upload' })
    fireEvent.click(uploadBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'task_plugin.write',
          context: {
            action: 'create',
            source_sha256: SAMPLE_SOURCE_SHA256,
          },
        })
      )
    })
    expect(uploadTaskPluginMock).not.toHaveBeenCalled()
    expect((sourceInput as HTMLTextAreaElement).value).toBe('export default {}')
    expect((remarkInput as HTMLInputElement).value).toBe('v1.2.0 note')

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-upload-1',
    })
    uploadTaskPluginMock.mockResolvedValueOnce(sampleDetail)
    fireEvent.click(uploadBtn)

    await waitFor(() => {
      expect(uploadTaskPluginMock).toHaveBeenCalledWith(
        'export default {}',
        'v1.2.0 note',
        '',
        'proof-upload-1'
      )
    })

    const activateBtn = await screen.findByRole('button', {
      name: 'Activate now',
    })
    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(activateBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenLastCalledWith(
        expect.objectContaining({
          scope: 'task_plugin.write',
          context: {
            action: 'activate',
            key: 'demo-plugin',
            version: '1.2.0',
          },
        })
      )
    })
    expect(activateTaskPluginMock).not.toHaveBeenCalled()
    expect(screen.getByRole('button', { name: 'Activate now' })).toBeTruthy()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-activate-2',
    })
    activateTaskPluginMock.mockResolvedValueOnce({ pricing_issues: [] })
    fireEvent.click(activateBtn)

    await waitFor(() => {
      expect(activateTaskPluginMock).toHaveBeenCalledWith(
        'demo-plugin',
        '1.2.0',
        'proof-activate-2'
      )
    })
  })

  it('requires task_plugin.write for create and activate in MarketplaceInstallDialog', async () => {
    const onOpenChange = vi.fn()
    fetchPluginSourceTextMock.mockResolvedValue('export default {}')
    computeSourceSha256Mock.mockResolvedValue('deadbeef')

    const target: MarketplaceInstallTarget = {
      source: {
        name: 'Official',
        index_url: 'https://plugins.example.com/index.json',
      },
      plugin: {
        key: 'demo-plugin',
        name: 'Demo Plugin',
        latest: '1.2.0',
        versions: [
          {
            version: '1.2.0',
            path: 'demo/plugin.js',
            sha256: 'deadbeef',
          },
        ],
      },
      version: '1.2.0',
      installState: { status: 'not_installed' },
    }

    renderWithQuery(
      <MarketplaceInstallDialog target={target} onOpenChange={onOpenChange} />
    )

    const installBtn = await screen.findByRole('button', {
      name: 'Install and enable',
    })
    await waitFor(() => {
      expect((installBtn as HTMLButtonElement).disabled).toBe(false)
    })

    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(installBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'task_plugin.write',
          context: {
            action: 'create',
            source_sha256: SAMPLE_SOURCE_SHA256,
          },
        })
      )
    })
    expect(installMarketplacePluginMock).not.toHaveBeenCalled()
    expect(onOpenChange).not.toHaveBeenCalled()

    requestVerificationMock
      .mockResolvedValueOnce({ proof_token: 'proof-mkt-create' })
      .mockResolvedValueOnce({ proof_token: 'proof-mkt-activate' })
    installMarketplacePluginMock.mockResolvedValueOnce(sampleDetail)
    activateTaskPluginMock.mockResolvedValueOnce({ pricing_issues: [] })

    fireEvent.click(installBtn)

    await waitFor(() => {
      expect(installMarketplacePluginMock).toHaveBeenCalledWith(
        expect.objectContaining({
          source: 'export default {}',
          sourceSha256: 'deadbeef',
        }),
        'proof-mkt-create'
      )
    })
    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenLastCalledWith(
        expect.objectContaining({
          scope: 'task_plugin.write',
          context: {
            action: 'activate',
            key: 'demo-plugin',
            version: '1.2.0',
          },
        })
      )
      expect(activateTaskPluginMock).toHaveBeenCalledWith(
        'demo-plugin',
        '1.2.0',
        'proof-mkt-activate'
      )
    })
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })

  it('requires task_plugin.write when activating a version or running dry run in PluginDetailSheet', async () => {
    getTaskPluginMock.mockResolvedValue(sampleDetail)
    getTaskPluginVersionsMock.mockResolvedValue([
      {
        id: 1,
        key: 'demo-plugin',
        api_version: 1,
        version: '1.1.0',
        source: 'export default {}',
        source_hash: 'h1',
        enabled: true,
        active: true,
        remark: 'current',
        created_at: 1_750_000_000,
      },
      {
        id: 2,
        key: 'demo-plugin',
        api_version: 1,
        version: '1.2.0',
        source: 'export default {}',
        source_hash: 'h2',
        enabled: true,
        active: false,
        remark: 'next',
        created_at: 1_750_000_100,
      },
    ])

    const pluginItem: TaskPluginListItem = {
      meta: sampleDetail.meta,
      source: 'override',
      enabled: true,
      active: true,
      source_hash: 'h1',
      remark: 'current',
      runtime_status: 'registered',
      channel_count: 0,
      in_flight_count: 0,
    }

    renderWithQuery(
      <PluginDetailSheet plugin={pluginItem} onOpenChange={vi.fn()} />
    )

    fireEvent.click(await screen.findByRole('tab', { name: 'Version history' }))
    const buttons = await screen.findAllByRole('button', {
      name: 'Activate / Roll back',
    })
    const inactiveBtn = buttons.find(
      (btn) => !(btn as HTMLButtonElement).disabled
    )
    expect(inactiveBtn).toBeDefined()

    requestVerificationMock.mockResolvedValueOnce(null)
    if (inactiveBtn) fireEvent.click(inactiveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'task_plugin.write',
          context: {
            action: 'activate',
            key: 'demo-plugin',
            version: '1.2.0',
          },
        })
      )
    })
    expect(activateTaskPluginMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-sheet-activate',
    })
    activateTaskPluginMock.mockResolvedValueOnce({ pricing_issues: [] })
    if (inactiveBtn) fireEvent.click(inactiveBtn)

    await waitFor(() => {
      expect(activateTaskPluginMock).toHaveBeenCalledWith(
        'demo-plugin',
        '1.2.0',
        'proof-sheet-activate'
      )
    })

    fireEvent.click(screen.getByRole('tab', { name: 'Plugin sandbox' }))
    const dryRunBtn = await screen.findByRole('button', { name: 'Run dry run' })
    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(dryRunBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenLastCalledWith(
        expect.objectContaining({
          scope: 'task_plugin.write',
          context: { action: 'dryrun', key: 'demo-plugin' },
        })
      )
    })
    expect(dryRunTaskPluginMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-dryrun-1',
    })
    dryRunTaskPluginMock.mockResolvedValueOnce({ ok: true })
    fireEvent.click(dryRunBtn)

    await waitFor(() => {
      expect(dryRunTaskPluginMock).toHaveBeenCalledWith(
        'demo-plugin',
        { hook: 'buildSubmitRequest', member: undefined, args: [{}] },
        'proof-dryrun-1'
      )
    })
  })

  it('requires task_plugin.write for updating marketplace sources', async () => {
    const onOpenChange = vi.fn()
    const sources = [
      { name: 'Official', index_url: 'https://plugins.example.com/index.json' },
    ]
    listMarketplaceSourcesMock.mockResolvedValueOnce(sources)

    renderWithQuery(
      <MarketplaceSourcesDialog open onOpenChange={onOpenChange} />
    )

    await screen.findByDisplayValue('Official')
    const saveBtn = screen.getByRole('button', { name: 'Save' })

    requestVerificationMock.mockResolvedValueOnce(null)
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(requestVerificationMock).toHaveBeenCalledWith(
        expect.objectContaining({
          scope: 'task_plugin.write',
          context: { action: 'marketplace_sources' },
        })
      )
    })
    expect(updateMarketplaceSourcesMock).not.toHaveBeenCalled()

    requestVerificationMock.mockResolvedValueOnce({
      proof_token: 'proof-mkt-sources',
    })
    updateMarketplaceSourcesMock.mockResolvedValueOnce(sources)
    fireEvent.click(saveBtn)

    await waitFor(() => {
      expect(updateMarketplaceSourcesMock).toHaveBeenCalledWith(
        sources,
        'proof-mkt-sources'
      )
    })
    expect(onOpenChange).toHaveBeenCalledWith(false)
  })
})
