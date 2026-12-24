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
import { I18nextProvider } from 'react-i18next'
import { toast } from 'sonner'
import { afterEach, describe, expect, it, onTestFinished, vi } from 'vitest'

import type { ModelProbeGroupConfig } from '@/features/model-status/api'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'

import { SettingsPageProvider } from '../components/settings-page-context'
import { monitorDefaults } from '../content/model-probe-defaults'
import { monitorKey } from '../content/model-probe-options'
import { ModelProbeSection } from '../content/model-probe-section'
import {
  sourceConfig,
  type OfficialSource,
} from '../content/model-probe-sources'

const group: ModelProbeGroupConfig = {
  groupId: 'alpha',
  categoryName: 'Alpha',
  probeModel: 'local',
  monitorMode: 'hybrid',
  trafficScope: 'model',
  sourceId: 'example',
  platform: 'example-ai',
}
const source: OfficialSource = {
  ...sourceConfig(),
  id: 'example',
  name: 'Example status',
  platform: 'example-ai',
  url: 'https://status.example.org/feed',
  format: 'rss',
  presetMatch: true,
  status: 'operational',
  lastCheckedAt: 1700000000,
}
async function renderSettings(
  initialGroups = [group],
  initialSources = [source],
  active = false,
  options: {
    models?: Promise<Record<string, string[]>>
    activeModels?: Record<string, string[]>
    suggestions?: Record<string, string>
    officialEnabled?: boolean
    diagnosticsReady?: Promise<void>
    status?: string
    statisticsModel?: string
    statisticsGroup?: string
    statisticsRows?: Array<{
      groupId: string
      trafficScope: string
      probeModel: string
      success: number
      failure: number
      trafficDataStatus: string
    }>
    diagnosticsError?: boolean
    diagnosticSources?: OfficialSource[]
  } = {}
) {
  const i18n = createInstance()
  await i18n.init({ lng: 'en', resources: { en: { translation: {} } } })
  const client = new QueryClient({
    defaultOptions: { queries: { retry: false } },
  })
  onTestFinished(() => client.clear())
  setAuthQueryData(client, ['system-options'], {
    success: true,
    data: [
      { key: 'console_setting.uptime_kuma_enabled', value: 'true' },
      { key: 'console_setting.active_probe_enabled', value: String(active) },
      {
        key: 'console_setting.uptime_kuma_groups',
        value: '[{"groupId":"old","categoryName":"Legacy"}]',
      },
    ],
  })
  const catalog = {
    suggestions: options.suggestions,
    groups: initialGroups,
    sources: options.diagnosticSources ?? initialSources,
    allowedHosts: ['status.example.org'],
  }
  const config = {
    version: 'v1',
    values: Object.fromEntries(
      Object.entries(monitorDefaults).map(([name, val]) => [name, String(val)])
    ),
    sources: initialSources.map(
      ({ status: _status, lastCheckedAt: _time, ...source }) => source
    ),
    groups: initialGroups,
  }
  config.values['console_setting.active_probe_enabled'] = String(active)
  config.values['console_setting.official_status_enabled'] = String(
    options.officialEnabled ?? true
  )
  const get = vi.spyOn(api, 'get').mockImplementation(async (url, request) => {
    if (url === '/api/uptime/probe/models') {
      const assigned = (await options.models) ?? { alpha: ['local'] }
      const data =
        api.getUri({ url, params: request?.params }) ===
        `${url}?include_active=true`
          ? { assigned, active: options.activeModels ?? assigned }
          : assigned
      return { data: { success: true, data: structuredClone(data) } }
    }

    if (url === '/api/uptime/sources') {
      if (options.diagnosticsReady) await options.diagnosticsReady
      if (options.diagnosticsError) throw new Error('offline')
    }
    const data: Record<string, unknown> = {
      '/api/option/monitor': config,
      '/api/uptime/sources': catalog,
      '/api/uptime/statistics': options.statisticsRows ?? [
        {
          groupId: options.statisticsGroup ?? 'alpha',
          trafficScope: 'model',
          probeModel: options.statisticsModel ?? 'local',
          success: 40,
          failure: 2,
          trafficDataStatus: options.status ?? 'insufficient_samples',
        },
      ],
      '/api/adty/admin/groups': ['alpha', 'empty'].map((id) => ({
        id,
        names: { en: id },
        descs: {},
        refs: { channels: 1 },
      })),
    }
    if (!(url in data)) throw new Error(`Unexpected GET ${url}`)
    return { data: { success: true, data: structuredClone(data[url]) } }
  })
  const patch = vi
    .spyOn(api, 'patch')
    .mockImplementation(async (_url, body) => {
      const { values } = body as { values: Record<string, string> }
      Object.assign(config.values, values)
      if ('console_setting.uptime_kuma_groups' in values) {
        config.groups = catalog.groups = JSON.parse(
          values['console_setting.uptime_kuma_groups']
        )
      }
      if ('console_setting.official_status_sources' in values) {
        config.sources = catalog.sources = JSON.parse(
          values['console_setting.official_status_sources']
        )
      }
      config.version = 'v2'
      return { data: { success: true, data: structuredClone(config) } }
    })
  const post = vi.spyOn(api, 'post').mockResolvedValue({
    data: {
      success: true,
      data: { status: 'operational', time: 1700000000 },
    },
  })
  const actions = document.body.appendChild(document.createElement('div'))
  render(
    <QueryClientProvider client={client}>
      <SettingsPageProvider actionsContainer={actions}>
        <I18nextProvider i18n={i18n}>
          <ModelProbeSection />
        </I18nextProvider>
      </SettingsPageProvider>
    </QueryClientProvider>
  )
  const save = await screen.findByRole('button', { name: 'Save Settings' })
  return { save, patch, post, catalog, config, client, get }
}

afterEach(() => {
  cleanup()
  document.body.replaceChildren()
  vi.useRealTimers()
  vi.restoreAllMocks()
})

const probeHeaders = {
  headers: { 'Idempotency-Key': expect.stringMatching(/\S+/) },
}

function change(label: string, value: string) {
  fireEvent.change(screen.getByLabelText(label), { target: { value } })
}
function click(name: string) {
  fireEvent.click(screen.getByRole('button', { name }))
}

function chooseModel(name: string) {
  const input = screen.getByRole('combobox', { name: 'Monitored model' })
  fireEvent.focus(input)
  fireEvent.mouseDown(screen.getByRole('option', { name }))
}

describe('Root monitoring settings', () => {
  it('keeps the model, source and switches visible while advanced rules and group options are collapsed', async () => {
    await renderSettings()
    expect(
      screen.getByRole('switch', { name: 'Enable Channel Status Monitor' })
    ).toBeChecked()
    expect(
      screen.getByRole('switch', { name: 'Official status' })
    ).toBeChecked()
    expect(
      screen.getByLabelText('Official refresh interval (minutes)')
    ).toHaveValue(5)
    expect(
      screen.getByLabelText('Mark data stale after (minutes)')
    ).toHaveValue(15)
    expect(screen.getByRole('switch', { name: 'Monitor Alpha' })).toBeChecked()
    expect(screen.getByLabelText('Official source')).toHaveValue('example')
    expect(await screen.findByDisplayValue('local')).toHaveAccessibleName(
      'Monitored model'
    )
    expect(
      screen.queryByRole('switch', { name: 'Paid active probes' })
    ).toBeNull()
    expect(
      screen.queryByRole('spinbutton', { name: 'Minimum traffic samples' })
    ).toBeNull()
    expect(
      screen.queryByRole('combobox', { name: 'Monitoring mode' })
    ).toBeNull()
    const advanced = screen.getByRole('button', { name: 'Advanced settings' })
    expect(advanced).toHaveAttribute('aria-expanded', 'false')
    fireEvent.click(advanced)
    expect(advanced).toHaveAttribute('aria-expanded', 'true')
    expect(
      screen.getByRole('switch', { name: 'Paid active probes' })
    ).not.toBeChecked()
    expect(
      screen.getByRole('spinbutton', { name: 'Minimum traffic samples' })
    ).toHaveValue(100)
  })

  it('requires an explicit supported model for a new group and leaves an unsuggested source unbound', async () => {
    const { save, patch, catalog } = await renderSettings([], [source], false, {
      models: Promise.resolve({
        alpha: ['local', 'other'],
        unrelated: ['foreign'],
      }),
      activeModels: { alpha: [] },
    })
    const add = (
      await screen.findAllByRole('button', { name: 'Add all groups' })
    )[0]
    await waitFor(() => expect(add).toBeEnabled())
    fireEvent.click(add)
    const input = screen.getByRole('combobox', { name: 'Monitored model' })
    expect(input).toHaveValue('')
    expect(input).toHaveAttribute('aria-invalid', 'true')
    expect(
      screen.getByRole('button', { name: 'Real traffic' })
    ).toHaveAttribute('aria-pressed', 'true')
    expect(screen.queryByLabelText('Official source')).toBeNull()
    expect(screen.getByLabelText('Traffic scope')).toHaveValue('model')
    const error = vi.spyOn(toast, 'error')
    fireEvent.click(save)
    await waitFor(() =>
      expect(error).toHaveBeenCalledWith(
        'Select a monitoring model supported by this group.'
      )
    )
    expect(patch).not.toHaveBeenCalled()
    expect(input).toHaveFocus()
    expect(screen.queryByRole('option', { name: 'foreign' })).toBeNull()
    fireEvent.mouseDown(screen.getByRole('option', { name: 'other' }))
    fireEvent.click(save)
    await waitFor(() =>
      expect(catalog.groups[0]).toMatchObject({
        groupId: 'alpha',
        monitorMode: 'traffic',
        probeModel: 'other',
        models: ['other'],
      })
    )
    expect(catalog.groups[0]).not.toHaveProperty('sourceId')
  })

  it.each(['official', 'traffic', 'hybrid', 'active'] as const)(
    'blocks clearing a saved model in %s mode even with group-wide traffic scope',
    async (monitorMode) => {
      const { save, patch } = await renderSettings([
        { ...group, monitorMode, trafficScope: 'group' },
      ])
      click('Clear local')
      const error = vi.spyOn(toast, 'error')
      fireEvent.click(save)
      await waitFor(() =>
        expect(error).toHaveBeenCalledWith(
          'Select a monitoring model supported by this group.'
        )
      )
      expect(screen.getByRole('alert')).toHaveTextContent(
        'Select a monitoring model supported by this group.'
      )
      expect(patch).not.toHaveBeenCalled()
    }
  )

  it.each(['official', 'traffic', 'hybrid'] as const)(
    'warns about a missing legacy %s model without blocking other edits or stopping, then requires one to resume',
    async (monitorMode) => {
      const legacy = {
        ...group,
        monitorMode,
        probeModel: undefined,
        trafficScope: 'group' as const,
      }
      const { save, patch, catalog } = await renderSettings([legacy])
      expect(
        screen.getByText(
          'This group has no monitoring model. Select one before re-enabling it.'
        )
      ).toBeVisible()
      expect(screen.getByLabelText('Monitored model')).toHaveAttribute(
        'aria-invalid',
        'false'
      )
      click('Advanced settings · Alpha')
      change('Description (optional)', 'Note')
      fireEvent.click(save)
      await waitFor(() => expect(catalog.groups[0].description).toBe('Note'))
      expect(catalog.groups[0]).not.toHaveProperty('probeModel')
      const toggle = await screen.findByRole('switch', {
        name: 'Monitor Alpha',
      })
      await waitFor(() => expect(toggle).toBeEnabled())
      fireEvent.click(toggle)
      fireEvent.click(save)
      await waitFor(() => expect(catalog.groups[0].enabled).toBe(false))
      await waitFor(() => expect(save).toBeDisabled())
      fireEvent.click(toggle)
      expect(screen.getByLabelText('Monitored model')).toHaveAttribute(
        'aria-invalid',
        'true'
      )
      const error = vi.spyOn(toast, 'error')
      fireEvent.click(save)
      await waitFor(() =>
        expect(error).toHaveBeenCalledWith(
          'Select a monitoring model supported by this group.'
        )
      )
      expect(patch).toHaveBeenCalledTimes(2)
      chooseModel('local')
      fireEvent.click(save)
      await waitFor(() =>
        expect(catalog.groups[0]).toMatchObject({
          enabled: true,
          probeModel: 'local',
        })
      )
    }
  )

  it('keeps a legacy group without assignments editable until switching to model-specific traffic', async () => {
    const { save, catalog, patch } = await renderSettings(
      [{ ...group, probeModel: undefined, trafficScope: 'group' }],
      [source],
      false,
      { models: Promise.resolve({ alpha: [] }) }
    )
    click('Advanced settings · Alpha')
    expect(screen.getByLabelText('Monitored model')).toBeDisabled()
    change('Description (optional)', 'Legacy note')
    fireEvent.click(save)
    await waitFor(() =>
      expect(catalog.groups[0].description).toBe('Legacy note')
    )
    await waitFor(() =>
      expect(screen.getByLabelText('Traffic scope')).toBeEnabled()
    )
    change('Traffic scope', 'model')
    expect(screen.getByRole('alert')).toHaveTextContent(
      'Select a monitoring model supported by this group.'
    )
    const error = vi.spyOn(toast, 'error')
    fireEvent.click(save)
    await waitFor(() =>
      expect(error).toHaveBeenCalledWith(
        'Select a monitoring model supported by this group.'
      )
    )
    expect(patch).toHaveBeenCalledTimes(1)
  })

  it('uses migrated groups and protects both persisted and draft source references', async () => {
    const { save, catalog } = await renderSettings()
    click('Advanced settings · Alpha')
    expect(screen.getByLabelText('Monitoring mode')).toHaveValue('hybrid')
    expect(screen.getByLabelText('Platform')).toHaveValue('example-ai')
    expect(
      await screen.findByText(/40 successful · 2 failed · Insufficient samples/)
    ).toBeVisible()
    const remove = within(
      screen.getByRole('region', { name: 'Official status sources' })
    ).getByRole('button', { name: 'Delete' })
    expect(remove).toBeDisabled()
    change('Monitoring mode', 'traffic')
    change('Traffic scope', 'group')
    expect(screen.getByLabelText('Monitored model')).toHaveValue('local')
    expect(remove).toBeDisabled()
    fireEvent.click(save)
    await waitFor(() => expect(remove).toBeEnabled())
    expect(catalog.groups[0]).toMatchObject({
      groupId: 'alpha',
      monitorMode: 'traffic',
      trafficScope: 'group',
      platform: 'example-ai',
    })
    expect(catalog.groups[0]).not.toHaveProperty('sourceId')
    change('Monitoring mode', 'official')
    expect(screen.getByLabelText('Monitored model')).toBeVisible()
    expect(screen.getByLabelText('Official source')).toHaveAttribute(
      'aria-invalid',
      'true'
    )
    change('Official source', 'example')
    expect(remove).toBeDisabled()
    fireEvent.click(save)
    await waitFor(() =>
      expect(catalog.groups[0]).toMatchObject({
        monitorMode: 'official',
        sourceId: 'example',
        probeModel: 'local',
      })
    )
  })
  it('validates thresholds, asks before enabling paid probes and retries the whole change after failure', async () => {
    const { save, patch } = await renderSettings([], [])
    click('Advanced settings')
    expect(screen.queryByText('Legacy')).toBeNull()
    change('Consecutive failures for degraded status', '18')
    expect(screen.getByText(/Down after 20 consecutive failures/)).toBeVisible()
    change('Consecutive failures for degraded status', '3')
    change('Minimum traffic samples', '0')
    click('Advanced settings')
    fireEvent.click(save)
    await waitFor(() =>
      expect(
        screen.getByRole('button', { name: 'Advanced settings' })
      ).toHaveAttribute('aria-expanded', 'true')
    )
    await waitFor(() =>
      expect(screen.getByLabelText('Minimum traffic samples')).toHaveAttribute(
        'aria-invalid',
        'true'
      )
    )
    change('Minimum traffic samples', '250')
    fireEvent.click(screen.getByRole('switch', { name: 'Paid active probes' }))
    fireEvent.click(save)
    await screen.findByText('Confirm paid probes')
    expect(patch).not.toHaveBeenCalled()
    patch.mockResolvedValueOnce({ data: { success: false, message: 'failed' } })
    click('Confirm and save')
    const request = {
      expected_version: 'v1',
      values: {
        'console_setting.status_min_samples': '250',
        'console_setting.active_probe_enabled': 'true',
      },
    }
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith('/api/option/monitor', request)
    )
    await waitFor(() => expect(save).toBeEnabled())
    fireEvent.click(save)
    fireEvent.click(
      await screen.findByRole('button', { name: 'Confirm and save' })
    )
    await waitFor(() =>
      expect(patch).toHaveBeenNthCalledWith(2, '/api/option/monitor', request)
    )
    await waitFor(() => expect(save).toBeDisabled())
  })
  it('cancelling a manual paid run sends nothing and confirmation targets only the selected group', async () => {
    const { post } = await renderSettings(
      [{ ...group, monitorMode: 'active', sourceId: undefined }],
      [],
      true
    )
    click('Advanced settings')
    click('Advanced settings · Alpha')
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Probe Group' })).toBeEnabled()
    )
    click('Probe all active groups')
    click('Cancel')
    expect(post).not.toHaveBeenCalled()
    click('Probe Group')
    const dialog = screen.getByRole('alertdialog')
    expect(dialog).toHaveTextContent('alpha')
    expect(dialog).toHaveTextContent('local')
    click('Run paid probe')
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith(
        '/api/uptime/probe',
        {
          expected_version: 'v1',
          group_id: 'alpha',
          model: 'local',
        },
        probeHeaders
      )
    )
  })
  it('tests the unsaved source directly, stores configuration without runtime fields and syncs by ID', async () => {
    const { patch, post } = await renderSettings([])
    click('Edit')
    change('Source name', 'Renamed')
    change('Feed URL', 'https://invalid.example.org/')
    click('Test source')
    expect(
      await screen.findByText('Use an approved HTTPS status host')
    ).toBeVisible()
    expect(post).not.toHaveBeenCalled()
    change('Feed URL', source.url)
    click('Test source')
    const expected = { ...sourceConfig(source), name: 'Renamed' }
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith('/api/uptime/sources/test', expected)
    )
    expect(patch).not.toHaveBeenCalled()
    click('Save source')
    await waitFor(() =>
      expect(patch).toHaveBeenCalledWith('/api/option/monitor', {
        expected_version: 'v1',
        values: {
          'console_setting.official_status_sources': JSON.stringify([expected]),
        },
      })
    )
    await screen.findByText('Renamed')
    click('Sync now')
    await waitFor(() =>
      expect(post).toHaveBeenCalledWith('/api/uptime/sources/sync', {
        id: 'example',
      })
    )
  })
  it('creates an RSS source and removes it only after confirmation when unused', async () => {
    const { catalog } = await renderSettings([], [])
    click('Add official source')
    change('Source ID', 'new-feed')
    change('Source name', 'My feed')
    change('Platform', 'vendor')
    change('Feed URL', source.url)
    change('Feed format', 'rss')
    click('Save source')
    await screen.findByText('My feed')
    click('Delete')
    expect(catalog.sources).toHaveLength(1)
    fireEvent.click(
      within(screen.getByRole('alertdialog')).getByRole('button', {
        name: 'Delete',
      })
    )
    await screen.findByText('No official sources configured')
    expect(catalog.sources).toEqual([])
  })
})

it('only shows region for cloud and RSS feeds and clears it when leaving that adapter', async () => {
  await renderSettings([], [{ ...source, region: 'west' }])
  click('Edit')
  expect(screen.getByLabelText('Region (optional)')).toHaveValue('west')
  change('Feed format', 'statuspage')
  expect(screen.queryByLabelText('Region (optional)')).toBeNull()
  change('Feed format', 'cloud')
  expect(screen.getByLabelText('Region (optional)')).toHaveValue('')
  change('Feed format', 'json')
  expect(screen.queryByLabelText('Region (optional)')).toBeNull()
})

it('keeps settings and group drafts on 409, ignores background versions and uses the version explicitly reloaded', async () => {
  const { save, client, config, patch } = await renderSettings()
  click('Advanced settings')
  click('Advanced settings · Alpha')
  change('Minimum traffic samples', '250')
  change('Display Name (optional)', 'Draft name')
  config.version = 'v3'
  config.values['console_setting.status_min_samples'] = '80'
  setAuthQueryData(client, monitorKey, structuredClone(config))
  patch.mockRejectedValueOnce({
    response: { status: 409, data: { success: false } },
  })
  fireEvent.click(save)
  const reload = await screen.findByRole('button', {
    name: 'Reload monitoring settings',
  })
  expect(patch.mock.calls[0][1]).toMatchObject({
    expected_version: 'v1',
    values: {
      'console_setting.status_min_samples': '250',
      'console_setting.uptime_kuma_groups':
        expect.stringContaining('Draft name'),
    },
  })
  expect(screen.getByLabelText('Minimum traffic samples')).toHaveValue(250)
  expect(screen.getByLabelText('Display Name (optional)')).toHaveValue(
    'Draft name'
  )
  expect(save).toBeDisabled()
  fireEvent.click(reload)
  await waitFor(() =>
    expect(screen.getByLabelText('Minimum traffic samples')).toHaveValue(80)
  )
  click('Advanced settings')
  click('Advanced settings · Alpha')
  expect(screen.getByLabelText('Display Name (optional)')).toHaveValue('Alpha')
  change('Minimum traffic samples', '150')
  click('Save Settings')
  await waitFor(() =>
    expect(patch).toHaveBeenLastCalledWith('/api/option/monitor', {
      expected_version: 'v3',
      values: { 'console_setting.status_min_samples': '150' },
    })
  )
})

it('retains a conflicting source dialog and lets the operator reload the changed catalog', async () => {
  const { patch, config } = await renderSettings()
  click('Edit')
  change('Source name', 'Draft source')
  config.sources = [{ ...source, name: 'Remote' }]
  config.version = 'v4'
  patch.mockRejectedValueOnce({
    response: { status: 409, data: { success: false } },
  })
  click('Save source')
  const dialog = within(screen.getByRole('dialog'))
  const reload = await dialog.findByRole('button', {
    name: 'Reload monitoring settings',
  })
  expect(dialog.getByLabelText('Source name')).toHaveValue('Draft source')
  expect(dialog.getByRole('button', { name: 'Save source' })).toBeDisabled()
  fireEvent.click(reload)
  expect(await screen.findByText('Remote')).toBeVisible()
  expect(patch).toHaveBeenCalledTimes(1)
})

it('advances the shared version after saving a source without losing a pending switch and clears cached status on switch save', async () => {
  const { client, patch, save } = await renderSettings([], [source])
  client.setQueryData(['status'], { uptime_kuma_enabled: true })
  window.localStorage.setItem('status', '{}')
  onTestFinished(() => window.localStorage.removeItem('status'))
  fireEvent.click(
    screen.getByRole('switch', { name: 'Enable Channel Status Monitor' })
  )
  click('Edit')
  change('Source name', 'Revised')
  click('Save source')
  await screen.findByText('Revised')
  await waitFor(() => expect(save).toBeEnabled())
  fireEvent.click(save)
  await waitFor(() =>
    expect(patch).toHaveBeenLastCalledWith('/api/option/monitor', {
      expected_version: 'v2',
      values: { 'console_setting.uptime_kuma_enabled': 'false' },
    })
  )
  await waitFor(() =>
    expect(client.getQueryState(['status'])?.isInvalidated).toBe(true)
  )
  expect(client.getQueryData(['status'])).toMatchObject({
    uptime_kuma_enabled: false,
  })
  expect(window.localStorage.getItem('status')).toBeNull()
})

it.each(['partial failure', 'network error'])(
  'refreshes diagnostics and channel status after synchronization ends with %s',
  async (failure) => {
    const { client, catalog, post } = await renderSettings()
    client.setQueryData(['model-probe', 'status'], [])
    catalog.sources = [{ ...source, lastError: 'Feed unavailable' }]
    if (failure === 'network error') {
      post.mockRejectedValueOnce(new Error(failure))
    } else {
      post.mockResolvedValueOnce({ data: { success: false, message: failure } })
    }
    click('Sync now')
    expect(await screen.findByText('Feed unavailable')).toBeVisible()
    expect(client.getQueryState(['model-probe', 'status'])?.isInvalidated).toBe(
      true
    )
  }
)

it.each(['vertex-gemini', 'azure-openai'])(
  'waits for models, excludes empty groups and only suggests %s until the operator binds a region',
  async (id) => {
    let complete!: (value: Record<string, string[]>) => void
    const pending = new Promise<Record<string, string[]>>((resolve) => {
      complete = resolve
    })
    const regional = { ...source, id, requiresRegion: true, region: '' }
    const { catalog, save } = await renderSettings(
      [],
      [
        regional,
        { ...regional, id: 'west', region: 'west' },
        { ...source, id: 'disabled', enabled: false },
      ],
      false,
      { models: pending, suggestions: { alpha: id } }
    )
    const add = (
      await screen.findAllByRole('button', { name: 'Add all groups' })
    )[0]
    expect(add).toBeDisabled()
    complete({ alpha: ['local'], empty: [] })
    await waitFor(() => expect(add).toBeEnabled())
    fireEvent.click(add)
    chooseModel('local')
    click('Advanced settings · alpha')
    expect(screen.getByLabelText('Monitoring mode')).toHaveValue('traffic')
    expect(screen.getByText(/Suggested source:/)).toBeVisible()
    change('Monitoring mode', 'hybrid')
    const select = screen.getByLabelText('Official source')
    expect(select).toHaveValue('')
    expect(
      within(select).getByRole('option', { name: new RegExp(id) })
    ).toBeDisabled()
    expect(
      within(select).getByRole('option', { name: /disabled/ })
    ).toBeDisabled()
    change('Official source', 'west')
    expect(screen.getByLabelText('Platform')).toHaveValue('')
    expect(screen.getByLabelText('Platform')).toHaveAttribute(
      'placeholder',
      'Inherit from source (example-ai)'
    )
    fireEvent.click(save)
    await waitFor(() => expect(catalog.groups).toHaveLength(1))
    expect(catalog.groups[0]).toMatchObject({
      groupId: 'alpha',
      probeModel: 'local',
      sourceId: 'west',
    })
    expect(catalog.groups[0]).not.toHaveProperty('platform')
  }
)

it.each([
  ['disabled', 'Traffic monitoring disabled'],
  ['unavailable', 'Traffic statistics unavailable'],
  ['no_data', 'No traffic data'],
  ['available', 'Sample minimum met'],
])(
  'uses the server statistics state %s rather than inferring from counts',
  async (status, label) => {
    await renderSettings([group], [source], false, { status })
    expect(await screen.findByText(new RegExp(label))).toBeVisible()
    if (status !== 'available') {
      expect(screen.queryByText(/40 successful/)).toBeNull()
    }
  }
)

it('preserves an explicit platform when the official source changes', async () => {
  const { save, catalog } = await renderSettings(
    [group],
    [source, { ...source, id: 'other', platform: 'other-provider' }]
  )
  change('Official source', 'other')
  click('Advanced settings · Alpha')
  expect(screen.getByLabelText('Platform')).toHaveValue('example-ai')
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      sourceId: 'other',
      platform: 'example-ai',
    })
  )
})

it('allows a stale group to be disabled even when it has no remaining models', async () => {
  const { save, catalog } = await renderSettings(
    [group],
    [{ ...source, enabled: false }],
    false,
    { models: Promise.resolve({ alpha: [] }) }
  )
  expect(
    await screen.findByText('Group alpha has no assigned models')
  ).toBeVisible()
  fireEvent.click(screen.getByRole('switch', { name: 'Monitor Alpha' }))
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      enabled: false,
      sourceId: 'example',
    })
  )
})

it('keeps batch add disabled after the model request fails and offers retry in the picker', async () => {
  let fail!: (error: Error) => void
  const models = new Promise<Record<string, string[]>>((_, reject) => {
    fail = reject
  })
  const { save } = await renderSettings([], [], false, { models })
  const add = (
    await screen.findAllByRole('button', { name: 'Add all groups' })
  )[0]
  fail(new Error('unavailable'))
  fireEvent.click(screen.getAllByRole('button', { name: 'Add Group' })[0])
  expect(await screen.findByText('Failed to load group models')).toBeVisible()
  expect(add).toBeDisabled()
  expect(save).toBeDisabled()
})

it('hides saved model statistics when the draft changes scope or clears its model', async () => {
  await renderSettings()
  await screen.findByText(/40 successful/)
  click('Advanced settings · Alpha')
  change('Traffic scope', 'group')
  expect(screen.queryByText(/40 successful|Insufficient samples/)).toBeNull()
  change('Traffic scope', 'model')
  expect(screen.getByText(/40 successful/)).toBeVisible()
  click('Clear local')
  expect(screen.queryByText(/40 successful|Insufficient samples/)).toBeNull()
})

it('does not show statistics fetched for a different model in the same group', async () => {
  await renderSettings([group], [source], false, { statisticsModel: 'other' })
  await screen.findByRole('button', { name: 'Clear local' })
  expect(screen.queryByText(/40 successful|Insufficient samples/)).toBeNull()
})

it('keeps the disabled legacy group and its mappings when another group is edited', async () => {
  const legacy = {
    categoryName: 'Archived',
    groupId: 'old',
    enabled: false,
    models: ['first', 'second'],
    probeModel: 'second',
    url: 'https://status.example.org/old',
    slug: 'old',
    monitorMap: { second: 'old-2' },
  }
  const { catalog, save } = await renderSettings([group, legacy])
  click('Advanced settings · Alpha')
  change('Display Name (optional)', 'Revised')
  fireEvent.click(save)
  await waitFor(() => expect(catalog.groups[0].categoryName).toBe('Revised'))
  expect(catalog.groups[1]).toMatchObject(legacy)
})

it('prevents synchronization of a regional template until a region is saved', async () => {
  const { post } = await renderSettings(
    [],
    [{ ...source, requiresRegion: true }]
  )
  const sync = screen.getByRole('button', { name: 'Sync now' })
  expect(sync).toBeDisabled()
  fireEvent.click(sync)
  expect(post).not.toHaveBeenCalled()
  click('Edit')
  change('Region (optional)', 'west')
  click('Save source')
  await waitFor(() => expect(sync).toBeEnabled())
  fireEvent.click(sync)
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith('/api/uptime/sources/sync', {
      id: 'example',
    })
  )
})

it.each(['snapshot', 'diagnostics', 'both'])(
  'does not suggest or automatically bind a repurposed preset rejected by %s',
  async (rejected) => {
    const { catalog, save } = await renderSettings(
      [],
      [{ ...source, presetMatch: rejected === 'diagnostics' }],
      false,
      {
        suggestions: { alpha: 'example' },
        diagnosticSources: [
          { ...source, presetMatch: rejected === 'snapshot' },
        ],
      }
    )
    const add = (
      await screen.findAllByRole('button', { name: 'Add all groups' })
    )[0]
    await waitFor(() => expect(add).toBeEnabled())
    fireEvent.click(add)
    chooseModel('local')
    click('Advanced settings · alpha')
    expect(screen.getByLabelText('Monitoring mode')).toHaveValue('traffic')
    expect(screen.queryByText(/Suggested source:/)).toBeNull()
    change('Monitoring mode', 'hybrid')
    expect(screen.getByLabelText('Official source')).toHaveValue('')
    change('Official source', 'example')
    fireEvent.click(save)
    await waitFor(() => expect(catalog.groups[0]?.sourceId).toBe('example'))
  }
)

it('uses the last saved version for all groups and requires a fresh confirmation after a 409', async () => {
  const models = { alpha: ['local'] }
  const { post, save, config, client } = await renderSettings(
    [{ ...group, monitorMode: 'active', sourceId: undefined }],
    [],
    true,
    { models: Promise.resolve(models) }
  )
  click('Advanced settings')
  const all = screen.getByRole('button', { name: 'Probe all active groups' })
  await waitFor(() => expect(all).toBeEnabled())
  click('Advanced settings · Alpha')
  change('Minimum traffic samples', '250')
  expect(all).toBeDisabled()
  expect(screen.getByRole('button', { name: 'Probe Group' })).toBeDisabled()
  fireEvent.click(save)
  await waitFor(() => expect(all).toBeEnabled())
  fireEvent.click(all)
  expect(screen.getByRole('alertdialog')).toHaveTextContent(
    /all enabled active groups/i
  )
  config.version = 'v3'
  config.groups = [{ ...config.groups[0], probeModel: 'revised' }]
  models.alpha = ['revised']
  setAuthQueryData(client, monitorKey, structuredClone(config))
  post.mockRejectedValueOnce({
    response: { status: 409, data: { success: false } },
  })
  click('Run paid probe')
  const reload = await screen.findByRole('button', {
    name: 'Reload monitoring settings',
  })
  expect(post).toHaveBeenCalledWith(
    '/api/uptime/probe',
    {
      expected_version: 'v2',
      all: true,
    },
    probeHeaders
  )
  expect(all).toBeDisabled()
  fireEvent.click(reload)
  await screen.findByDisplayValue('revised')
  click('Advanced settings · Alpha')
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Probe Group' })).toBeEnabled()
  )
  expect(post).toHaveBeenCalledTimes(1)
  click('Probe Group')
  expect(screen.getByRole('alertdialog')).toHaveTextContent('revised')
  click('Run paid probe')
  await waitFor(() =>
    expect(post).toHaveBeenLastCalledWith(
      '/api/uptime/probe',
      {
        expected_version: 'v3',
        group_id: 'alpha',
        model: 'revised',
      },
      probeHeaders
    )
  )
})

it('keeps the saved target usable when a 409 reports another probe already in progress', async () => {
  const { post } = await renderSettings(
    [{ ...group, monitorMode: 'active', sourceId: undefined }],
    [],
    true
  )
  const notify = vi.spyOn(toast, 'error')
  const message =
    'A model probe run is already in progress. Please retry shortly.'
  post.mockRejectedValueOnce({
    response: { status: 409, data: { message_key: message, message } },
  })
  click('Advanced settings · Alpha')
  const single = screen.getByRole('button', { name: 'Probe Group' })
  await waitFor(() => expect(single).toBeEnabled())
  fireEvent.click(single)
  click('Run paid probe')
  await waitFor(() => expect(notify).toHaveBeenCalledWith(message))
  expect(screen.queryByText('Reload monitoring settings')).toBeNull()
  expect(single).toBeEnabled()
  expect(post).toHaveBeenCalledTimes(1)
})

it.each(['Add Group', 'Add all groups'])(
  '%s waits for initial source recommendations and defaults a trusted nonregional preset to official monitoring',
  async (action) => {
    let release!: () => void
    const { save, catalog } = await renderSettings([], [source], false, {
      suggestions: { alpha: 'example' },
      diagnosticsReady: new Promise((resolve) => {
        release = resolve
      }),
    })
    const add = await screen.findByRole('button', { name: action })
    expect(add).toBeDisabled()
    release()
    await waitFor(() => expect(add).toBeEnabled())
    fireEvent.click(add)
    if (action === 'Add Group') {
      const choice = await screen.findByRole('button', { name: /^alpha / })
      await waitFor(() => expect(choice).toBeEnabled())
      fireEvent.click(choice)
    }
    expect(
      screen.getByRole('button', { name: 'Official source' })
    ).toHaveAttribute('aria-pressed', 'true')
    expect(screen.getByLabelText('Official source')).toHaveValue('example')
    expect(screen.queryByLabelText('Traffic scope')).toBeNull()
    chooseModel('local')
    fireEvent.click(save)
    await waitFor(() =>
      expect(catalog.groups[0]).toMatchObject({
        monitorMode: 'official',
        sourceId: 'example',
      })
    )
  }
)

it.each(['Add Group', 'Add all groups'])(
  '%s waits for fresh recommendations after re-enabling a saved preset',
  async (action) => {
    const options: { diagnosticsReady?: Promise<void> } = {}
    const { catalog, config, patch } = await renderSettings(
      [],
      [{ ...source, enabled: false }],
      false,
      options
    )
    const add = await screen.findByRole('button', { name: action })
    await waitFor(() => expect(add).toBeEnabled())
    click('Edit')
    fireEvent.click(screen.getByRole('switch', { name: 'Enable source' }))

    // The PATCH confirms the preset before the new recommendations arrive.
    let release!: () => void
    options.diagnosticsReady = new Promise((resolve) => {
      release = resolve
    })
    patch.mockResolvedValueOnce({
      data: {
        success: true,
        data: { ...config, version: 'v2', sources: [source] },
      },
    })
    catalog.sources = [source]
    catalog.suggestions = { alpha: source.id }
    click('Save source')
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    await waitFor(() =>
      expect(
        screen.getByRole('switch', { name: 'Official status' })
      ).toBeEnabled()
    )
    expect(add).toBeDisabled()
    release()
    await waitFor(() => expect(add).toBeEnabled())
    fireEvent.click(add)
    if (action === 'Add Group') {
      const choice = await screen.findByRole('button', { name: /^alpha / })
      await waitFor(() => expect(choice).toBeEnabled())
      fireEvent.click(choice)
    }
    expect(screen.getByLabelText('Official source')).toHaveValue(source.id)
    expect(screen.queryByLabelText('Traffic scope')).toBeNull()
  }
)

it('uses unsaved monitoring switches for new groups without changing existing bindings', async () => {
  const existing = {
    ...group,
    groupId: 'beta',
    categoryName: 'Beta',
    monitorMode: 'official' as const,
  }
  const { save, catalog, config } = await renderSettings(
    [existing],
    [source],
    false,
    {
      suggestions: { alpha: source.id },
      models: Promise.resolve({ alpha: ['local'], beta: ['local'] }),
    }
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Edit' })).toBeEnabled()
  )
  fireEvent.click(screen.getByRole('switch', { name: 'Official status' }))
  click('Advanced settings')
  fireEvent.click(screen.getByRole('switch', { name: 'Real traffic' }))
  click('Add all groups')
  const alpha = within(screen.getByRole('group', { name: 'alpha' }))
  expect(
    alpha.getByRole('button', { name: 'Real traffic', pressed: true })
  ).toBeVisible()
  expect(alpha.getByText('Site traffic monitoring is off')).toBeVisible()
  expect(
    within(screen.getByRole('group', { name: 'Beta' })).getByText(
      'Official monitoring is off'
    )
  ).toBeVisible()
  fireEvent.click(alpha.getByRole('button', { name: 'Official source' }))
  expect(alpha.getByText('Official monitoring is off')).toBeVisible()
  fireEvent.change(alpha.getByLabelText('Official source'), {
    target: { value: source.id },
  })
  fireEvent.focus(alpha.getByLabelText('Monitored model'))
  fireEvent.mouseDown(screen.getByRole('option', { name: 'local' }))
  fireEvent.click(save)
  await waitFor(() => expect(catalog.groups).toHaveLength(2))
  expect(catalog.groups[0]).toMatchObject(existing)
  expect(catalog.groups[1]).toMatchObject({
    monitorMode: 'official',
    sourceId: source.id,
  })
  expect(config.values['console_setting.official_status_enabled']).toBe('false')
  expect(config.values['console_setting.traffic_enabled']).toBe('false')
})

it('defaults to traffic with official monitoring off even when a matching source is available', async () => {
  await renderSettings([], [source], false, {
    officialEnabled: false,
    suggestions: { alpha: source.id },
  })
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Edit' })).toBeEnabled()
  )
  const add = await screen.findByRole('button', { name: 'Add all groups' })
  await waitFor(() => expect(add).toBeEnabled())
  fireEvent.click(add)
  expect(
    screen.getByRole('button', { name: 'Real traffic', pressed: true })
  ).toBeVisible()
  expect(screen.queryByLabelText('Official source')).toBeNull()
})

it('permits manual binding from the saved catalog when recommendations fail', async () => {
  const { save, catalog } = await renderSettings([], [source], false, {
    diagnosticsError: true,
  })
  await screen.findByText('Failed to load monitoring sources')
  const add = await screen.findByRole('button', { name: 'Add all groups' })
  await waitFor(() => expect(add).toBeEnabled())
  fireEvent.click(add)
  chooseModel('local')
  click('Official source')
  change('Official source', source.id)
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      monitorMode: 'official',
      sourceId: source.id,
    })
  )
})

it('keeps paid shutdown and adding traffic groups usable while initial recommendations are pending', async () => {
  let release!: () => void
  const { save, config } = await renderSettings([paidGroup], [source], true, {
    diagnosticsReady: new Promise((resolve) => {
      release = resolve
    }),
    models: Promise.resolve({ alpha: ['local'], empty: ['other'] }),
  })
  const add = await screen.findByRole('button', { name: 'Add all groups' })
  await waitFor(() =>
    expect(screen.getByLabelText('Monitored model')).toBeEnabled()
  )
  expect(add).toBeDisabled()
  click('Advanced settings')
  const paid = screen.getByRole('switch', { name: 'Paid active probes' })
  fireEvent.click(paid)
  fireEvent.click(save)
  await waitFor(() =>
    expect(config.values['console_setting.active_probe_enabled']).toBe('false')
  )
  await waitFor(() => expect(paid).toBeEnabled())
  fireEvent.click(screen.getByRole('switch', { name: 'Official status' }))
  expect(add).toBeEnabled()
  fireEvent.click(add)
  expect(
    screen.getByRole('button', { name: 'Real traffic', pressed: true })
  ).toBeVisible()
  release()
})

it('keeps a legacy group on traffic after changing the preset component with a pending group note', async () => {
  const preset = {
    ...source,
    id: 'codex-api',
    format: 'statuspage' as const,
    component: 'Codex',
  }
  const beta = {
    ...group,
    groupId: 'beta',
    categoryName: 'Codex',
    sourceId: preset.id,
  }
  const { save, config, catalog, patch } = await renderSettings(
    [{ ...group, monitorMode: 'traffic', sourceId: undefined }, beta],
    [preset],
    false,
    { models: Promise.resolve({ alpha: ['local'], beta: ['local'] }) }
  )
  click('Advanced settings · Alpha')
  change('Description (optional)', 'Draft A')
  click('Edit')
  change('Service component', 'Images')
  // The source-only PATCH returns the server's new interpretation of legacy B.
  config.groups = [
    config.groups[0],
    { ...beta, monitorMode: 'traffic', sourceId: undefined },
  ]
  click('Save source')
  await waitFor(() => expect(catalog.sources[0].component).toBe('Images'))
  await waitFor(() => expect(save).toBeEnabled())
  fireEvent.click(save)
  await waitFor(() => expect(catalog.groups[0].description).toBe('Draft A'))
  expect(patch.mock.calls[1][1]).toMatchObject({ expected_version: 'v2' })
  expect(catalog.groups[1].monitorMode).toBe('traffic')
  expect(catalog.groups[1]).not.toHaveProperty('sourceId')
})

it('requires explicit removal of retired secondary models before enabling a legacy group', async () => {
  const legacy = {
    ...group,
    enabled: false,
    models: ['local', 'retired', 'second'],
    slug: 'archive',
    monitorMap: { second: 'old' },
  }
  const { save, catalog, patch } = await renderSettings(
    [legacy],
    [source],
    false,
    {
      models: Promise.resolve({ alpha: ['local', 'second'] }),
    }
  )
  const enable = screen.getByRole('switch', { name: 'Monitor Alpha' })
  fireEvent.click(enable)
  expect(await screen.findByRole('alert')).toHaveTextContent('retired')
  const error = vi.spyOn(toast, 'error')
  fireEvent.click(save)
  await waitFor(() =>
    expect(error).toHaveBeenCalledWith(expect.stringContaining('retired'))
  )
  expect(patch).not.toHaveBeenCalled()
  click('Remove unassigned models')
  expect(screen.queryByText(/retired/)).toBeNull()
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      ...legacy,
      enabled: true,
      models: ['local', 'second'],
    })
  )
})

it('shows per-target delivery on partial success and requires review before a fresh paid run', async () => {
  const targets = ['alpha', 'beta', 'gamma', 'delta', 'epsilon'].map((id) => ({
    ...group,
    groupId: id,
    categoryName: id,
    monitorMode: 'active' as const,
    sourceId: undefined,
    probeModel: `model-${id}`,
  }))
  const { post, client } = await renderSettings(targets, [], true, {
    models: Promise.resolve(
      Object.fromEntries(targets.map((g) => [g.groupId, [g.probeModel]]))
    ),
  })
  const success = vi.spyOn(toast, 'success')
  client.setQueryData(['model-probe', 'status'], [])
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        probed: 2,
        up: 1,
        down: 1,
        partial: true,
        results: [
          { groupId: 'alpha', model: 'model-alpha', sent: true, status: 'up' },
          { groupId: 'beta', model: 'model-beta', sent: true, status: 'down' },
          {
            groupId: 'gamma',
            model: 'model-gamma',
            sent: false,
            status: 'skipped',
          },
          {
            groupId: 'delta',
            model: 'model-delta',
            sent: false,
            status: 'unconfirmed',
          },
          {
            groupId: 'epsilon',
            model: 'model-epsilon',
            sent: true,
            status: 'unconfirmed',
          },
        ],
      },
    },
  })
  click('Advanced settings')
  const all = screen.getByRole('button', { name: 'Probe all active groups' })
  await waitFor(() => expect(all).toBeEnabled())
  fireEvent.click(all)
  click('Run paid probe')
  const alert = await screen.findByRole('alert')
  expect(alert).toHaveFocus()
  const report = within(alert)
  const rows = report.getAllByRole('listitem')
  expect(rows[0]).toHaveTextContent(/alpha.*model-alpha.*Sent.*Healthy/)
  expect(rows[1]).toHaveTextContent(/beta.*model-beta.*Sent.*Abnormal/)
  expect(rows[2]).toHaveTextContent(/gamma.*model-gamma.*Not sent/)
  expect(rows[3]).toHaveTextContent(/delta.*model-delta.*Unconfirmed/)
  expect(rows[4]).toHaveTextContent(
    /epsilon.*model-epsilon.*Sent.*Result unconfirmed/
  )
  expect(success).not.toHaveBeenCalled()
  expect(client.getQueryState(['model-probe', 'status'])?.isInvalidated).toBe(
    true
  )
  expect(all).toBeDisabled()
  expect(post).toHaveBeenCalledExactlyOnceWith(
    '/api/uptime/probe',
    { expected_version: 'v1', all: true },
    probeHeaders
  )
  click('I have reviewed the results')
  await waitFor(() => expect(all).toBeEnabled())
  fireEvent.click(all)
  expect(screen.getByRole('alertdialog')).toBeVisible()
  click('Run paid probe')
  await waitFor(() =>
    expect(post).toHaveBeenNthCalledWith(
      2,
      '/api/uptime/probe',
      { expected_version: 'v1', all: true },
      probeHeaders
    )
  )
  expect(post.mock.calls[1][2]?.headers?.['Idempotency-Key']).not.toBe(
    post.mock.calls[0][2]?.headers?.['Idempotency-Key']
  )
})

it('blocks a competing manual binding when a source save changes the inferred binding', async () => {
  const { config, save, patch } = await renderSettings()
  click('Advanced settings · Alpha')
  change('Monitoring mode', 'official')
  click('Edit')
  change('Component (optional)', 'Images')
  config.groups = [{ ...group, monitorMode: 'traffic', sourceId: undefined }]
  click('Save source')
  expect(
    await screen.findByRole('button', { name: 'Reload monitoring settings' })
  ).toBeVisible()
  expect(screen.getByLabelText('Monitoring mode')).toHaveValue('official')
  expect(save).toBeDisabled()
  expect(patch).toHaveBeenCalledTimes(1)
})

const paidGroup = {
  ...group,
  monitorMode: 'active' as const,
  sourceId: undefined,
}

it('filters only the active model picker on mode switches and requires a supported replacement before saving', async () => {
  const { save, patch, catalog } = await renderSettings(
    [group],
    [source],
    false,
    {
      models: Promise.resolve({ alpha: ['local', 'azure-only'] }),
      activeModels: { alpha: ['local'], beta: ['azure-only'] },
    }
  )
  const input = screen.getByLabelText('Monitored model')
  await waitFor(() => expect(input).toBeEnabled())
  chooseModel('azure-only')
  fireEvent.blur(input)
  click('Advanced settings · Alpha')
  change('Monitoring mode', 'active')
  expect(input).toHaveValue('azure-only')
  expect(input).toHaveAttribute('aria-invalid', 'true')
  expect(screen.getByRole('alert')).toHaveTextContent(/active probes/)
  fireEvent.focus(input)
  expect(screen.getByRole('option', { name: 'local' })).toBeVisible()
  expect(screen.queryByRole('option', { name: 'azure-only' })).toBeNull()
  fireEvent.blur(input)
  const error = vi.spyOn(toast, 'error')
  fireEvent.click(save)
  await waitFor(() =>
    expect(error).toHaveBeenCalledWith(expect.stringMatching(/active probes/))
  )
  expect(patch).not.toHaveBeenCalled()

  for (const mode of ['traffic', 'official', 'hybrid']) {
    change('Monitoring mode', mode)
    expect(input).toHaveAttribute('aria-invalid', 'false')
    fireEvent.focus(input)
    expect(screen.getByRole('option', { name: 'azure-only' })).toBeVisible()
    fireEvent.blur(input)
  }
  change('Monitoring mode', 'active')
  chooseModel('local')
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      monitorMode: 'active',
      probeModel: 'local',
      models: ['local'],
    })
  )
})

it('prevents a saved legacy active target with no eligible model from running or being reactivated, but allows stopping it', async () => {
  const legacy = {
    ...paidGroup,
    categoryName: 'alpha',
    groupId: undefined,
    probeModel: undefined,
    models: ['azure-only'],
  }
  const { save, patch, catalog } = await renderSettings([legacy], [], true, {
    models: Promise.resolve({ alpha: ['azure-only'] }),
    activeModels: { alpha: [] },
  })
  expect(await screen.findByRole('alert')).toHaveTextContent(
    /No models.*active probes/
  )
  const input = screen.getByLabelText('Monitored model')
  expect(input).toHaveValue('azure-only')
  expect(input).toBeDisabled()
  expect(input).toHaveAttribute('aria-invalid', 'true')
  click('Advanced settings')
  click('Advanced settings · alpha')
  expect(screen.getByRole('button', { name: 'Probe Group' })).toBeDisabled()
  expect(
    screen.getByRole('button', { name: 'Probe all active groups' })
  ).toBeDisabled()
  const paid = screen.getByRole('switch', { name: 'Paid active probes' })
  fireEvent.click(paid)
  fireEvent.click(save)
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  await waitFor(() => expect(paid).toBeEnabled())
  fireEvent.click(paid)
  const error = vi.spyOn(toast, 'error')
  fireEvent.click(save)
  await waitFor(() =>
    expect(error).toHaveBeenCalledWith(
      expect.stringMatching(/No models.*active probes/)
    )
  )
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(patch).toHaveBeenCalledTimes(1)
  fireEvent.click(paid)
  fireEvent.click(screen.getByRole('switch', { name: 'Monitor alpha' }))
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      enabled: false,
      models: ['azure-only'],
    })
  )
})

it('does not trust an unchanged model when switching to active during a failed lookup and revalidates the draft on retry', async () => {
  let reject!: (error: Error) => void
  const options = {
    models: new Promise<Record<string, string[]>>((_, fail) => {
      reject = fail
    }),
    activeModels: { alpha: ['supported'] },
  }
  const { save, patch, catalog } = await renderSettings(
    [group],
    [source],
    false,
    options
  )
  click('Advanced settings · Alpha')
  change('Monitoring mode', 'active')
  const input = screen.getByLabelText('Monitored model')
  expect(input).toBeDisabled()
  reject(new Error('unavailable'))
  const retry = await screen.findByRole('button', { name: 'Retry' })
  expect(input).toBeDisabled()
  expect(input).toHaveValue('local')
  const error = vi.spyOn(toast, 'error')
  fireEvent.click(save)
  await waitFor(() =>
    expect(error).toHaveBeenCalledWith('Failed to load group models')
  )
  expect(patch).not.toHaveBeenCalled()
  options.models = Promise.resolve({ alpha: ['local', 'supported'] })
  fireEvent.click(retry)
  await waitFor(() => expect(input).toBeEnabled())
  expect(input).toHaveAttribute('aria-invalid', 'true')
  chooseModel('supported')
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      monitorMode: 'active',
      probeModel: 'supported',
    })
  )
})

it.each([
  { reason: 'fails', response: { success: false, message: 'unavailable' } },
  {
    reason: 'returns only assignments',
    response: { success: true, data: { alpha: ['local'] } },
  },
])(
  'discards cached active options and blocks confirmation when refresh $reason',
  async ({ response }) => {
    const { get, client, post } = await renderSettings([paidGroup], [], true)
    click('Advanced settings · Alpha')
    const run = screen.getByRole('button', { name: 'Probe Group' })
    await waitFor(() => expect(run).toBeEnabled())
    fireEvent.click(run)
    const confirm = screen.getByRole('button', { name: 'Run paid probe' })
    get.mockResolvedValueOnce({ data: response })
    await act(() =>
      client.invalidateQueries({
        queryKey: ['model-probe', 'available-models'],
      })
    )
    await waitFor(() => expect(confirm).toBeDisabled())
    click('Cancel')
    expect(screen.getByLabelText('Monitored model')).toBeDisabled()
    expect(run).toBeDisabled()
    expect(post).not.toHaveBeenCalled()
    fireEvent.click(await screen.findByRole('button', { name: 'Retry' }))
    await waitFor(() => expect(run).toBeEnabled())
  }
)

it('keeps assigned legacy secondary models that cannot serve as the active primary', async () => {
  const legacy = { ...paidGroup, models: ['azure-only', 'local', 'retired'] }
  const { save, catalog } = await renderSettings([legacy], [], false, {
    models: Promise.resolve({ alpha: ['azure-only', 'local'] }),
    activeModels: { alpha: ['local'] },
  })
  expect(await screen.findByRole('alert')).toHaveTextContent(
    'Unassigned models: retired'
  )
  click('Remove unassigned models')
  expect(screen.queryByRole('alert')).toBeNull()
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      probeModel: 'local',
      models: ['azure-only', 'local'],
    })
  )
})

it('recovers a lost paid response with the original request after remount and retains partial results across conflict reload', async () => {
  const first = await renderSettings([paidGroup], [], true)
  first.post.mockRejectedValueOnce(new Error('connection lost'))
  click('Advanced settings · Alpha')
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Probe Group' })).toBeEnabled()
  )
  click('Probe Group')
  click('Run paid probe')
  await screen.findByRole('button', { name: 'Retry original request' })
  const original = first.post.mock.calls[0]
  cleanup()
  document.body.replaceChildren()
  vi.restoreAllMocks()
  const { post, patch, config, save } = await renderSettings(
    [paidGroup],
    [],
    true
  )
  expect(post).not.toHaveBeenCalled()
  post.mockResolvedValueOnce({
    data: {
      success: true,
      data: {
        partial: true,
        probed: 0,
        results: [
          {
            groupId: 'alpha',
            model: 'local',
            sent: true,
            status: 'unconfirmed',
          },
        ],
      },
    },
  })
  click('Retry original request')
  await screen.findByText('Sent · Result unconfirmed')
  expect(post.mock.calls[0]).toEqual(original)
  config.version = 'v2'
  config.values['console_setting.status_min_samples'] = '102'
  patch.mockRejectedValueOnce({ response: { status: 409 } })
  click('Advanced settings')
  change('Minimum traffic samples', '101')
  fireEvent.click(save)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Reload monitoring settings' })
  )
  await waitFor(() =>
    expect(screen.getByLabelText('Minimum traffic samples')).toHaveValue(102)
  )
  click('Advanced settings')
  expect(screen.getByText('Sent · Result unconfirmed')).toBeVisible()
  expect(
    screen.getByRole('button', { name: 'Probe all active groups' })
  ).toBeDisabled()
  click('I have reviewed the results')
  await waitFor(() =>
    expect(
      screen.getByRole('button', { name: 'Probe all active groups' })
    ).toBeEnabled()
  )
})
it('lets Root stop paid probes without source diagnostics and retires cached healthy rows', async () => {
  const { save, client, patch } = await renderSettings([paidGroup], [], true, {
    diagnosticsError: true,
  })
  setAuthQueryData(
    client,
    ['model-probe', 'status'],
    [{ health: 'operational', uptime: 1 }]
  )
  click('Advanced settings')
  fireEvent.click(screen.getByRole('switch', { name: 'Paid active probes' }))
  fireEvent.click(save)
  await waitFor(() =>
    expect(patch).toHaveBeenCalledWith('/api/option/monitor', {
      expected_version: 'v1',
      values: { 'console_setting.active_probe_enabled': 'false' },
    })
  )
  await waitFor(() =>
    expect(
      client
        .getQueriesData({ queryKey: ['model-probe', 'status'] })
        .some(([, rows]) => Array.isArray(rows) && rows.length > 0)
    ).toBe(false)
  )
})
it('pins a legacy paid group before renaming and uses its stable ID for a single run', async () => {
  const { save, patch, post } = await renderSettings(
    [{ ...paidGroup, groupId: undefined, categoryName: 'alpha' }],
    [],
    true
  )
  click('Advanced settings · alpha')
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Probe Group' })).toBeEnabled()
  )
  click('Probe Group')
  click('Run paid probe')
  await waitFor(() =>
    expect(post).toHaveBeenCalledWith(
      '/api/uptime/probe',
      { group_id: 'alpha', expected_version: 'v1', model: 'local' },
      probeHeaders
    )
  )
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Probe Group' })).toBeEnabled()
  )
  change('Display Name (optional)', 'beta')
  fireEvent.click(save)
  fireEvent.click(
    await screen.findByRole('button', { name: 'Confirm and save' })
  )
  await waitFor(() => expect(patch).toHaveBeenCalledTimes(1))
  expect(
    JSON.parse(
      (patch.mock.calls[0][1] as { values: Record<string, string> }).values[
        'console_setting.uptime_kuma_groups'
      ]
    )[0]
  ).toMatchObject({ groupId: 'alpha', categoryName: 'beta' })
})
it('drops an automatic binding when a re-added draft group outlives its original preset', async () => {
  const { save, config, catalog } = await renderSettings(
    [group],
    [source],
    false,
    { suggestions: { alpha: 'example' } }
  )
  fireEvent.click(
    within(screen.getByRole('group', { name: 'Alpha' })).getByRole('button', {
      name: 'Delete',
    })
  )
  fireEvent.click(
    within(screen.getByRole('alertdialog')).getByRole('button', {
      name: 'Delete',
    })
  )
  const add = (
    await screen.findAllByRole('button', { name: 'Add all groups' })
  )[0]
  await waitFor(() => expect(add).toBeEnabled())
  fireEvent.click(add)
  expect(screen.getByLabelText('Official source')).toHaveValue('example')
  click('Advanced settings · alpha')
  click('Edit')
  change('Component (optional)', 'Images')
  config.groups = catalog.groups = [
    { ...group, monitorMode: 'traffic', sourceId: undefined },
  ]
  catalog.suggestions = {}
  click('Save source')
  await waitFor(() => expect(catalog.sources[0].component).toBe('Images'))
  await waitFor(() => expect(save).toBeEnabled())
  expect(screen.getByLabelText('Monitoring mode')).toHaveValue('traffic')
})
it('steps down source diagnostics at each server deadline without waiting for another request', async () => {
  vi.useFakeTimers({ now: 1800000000000, toFake: ['Date'] })
  await renderSettings(
    [group],
    [
      {
        ...source,
        status: 'major_outage',
        serverTime: 1800000120,
        validUntil: 1800000122,
        officialImpacts: { major_outage: 1800000122, degraded: 1800000124 },
      },
    ]
  )
  expect(screen.getByText('Major outage')).toBeVisible()
  vi.setSystemTime(1800000002000)
  fireEvent(window, new Event('pageshow'))
  expect(screen.getByText('Degraded')).toBeVisible()
  vi.setSystemTime(1800000004000)
  fireEvent(window, new Event('pageshow'))
  expect(screen.getByText('Stale data')).toBeVisible()
})

it('matches a legacy traffic diagnostic without a group ID to its unique saved target', async () => {
  await renderSettings(
    [{ ...group, groupId: undefined, categoryName: 'alpha' }],
    [source],
    false,
    { statisticsGroup: '' }
  )
  expect(await screen.findByText(/40 successful · 2 failed/)).toBeVisible()
  click('Advanced settings · alpha')
  change('Display Name (optional)', 'New name')
  expect(screen.getByText(/40 successful · 2 failed/)).toBeVisible()
})
it('retires a healthy source if both sync and diagnostics fail and keeps the paid switch usable', async () => {
  const { get, post } = await renderSettings(
    [group],
    [{ ...source, lastCheckedAt: Math.floor(Date.now() / 1000) }],
    true
  )
  expect(await screen.findByText('Healthy')).toBeVisible()
  post.mockResolvedValueOnce({
    data: { success: false, message: 'sync failed' },
  })
  get.mockRejectedValueOnce(new Error('offline'))
  click('Sync now')
  await screen.findByText('Failed to load monitoring sources')
  expect(screen.queryByText('Healthy')).toBeNull()
  click('Advanced settings')
  await waitFor(() =>
    expect(
      screen.getByRole('switch', { name: 'Paid active probes' })
    ).toBeEnabled()
  )
})
it('does not send a paid request if the confirmation cannot survive a reload', async () => {
  const { post } = await renderSettings([paidGroup], [], true)
  const message = vi.spyOn(toast, 'error')
  click('Advanced settings · Alpha')
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Probe Group' })).toBeEnabled()
  )
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new Error('storage disabled')
  })
  click('Probe Group')
  click('Run paid probe')
  expect(message).toHaveBeenCalledWith(
    expect.stringContaining('Cannot save the probe receipt')
  )
  expect(post).not.toHaveBeenCalled()
})

it('uses saved order for two unnamed statistics rows even when the editor sorts the legacy groups differently', async () => {
  const groups = ['beta', 'alpha'].map((categoryName) => ({
    ...group,
    categoryName,
    groupId: undefined,
  }))
  const statisticsRows = [45, 26].map((success) => ({
    groupId: '',
    trafficScope: 'model',
    probeModel: 'local',
    success,
    failure: 2,
    trafficDataStatus: 'insufficient_samples',
  }))
  await renderSettings(groups, [source], false, {
    models: Promise.resolve({ alpha: ['local'], beta: ['local'] }),
    statisticsRows,
  })
  const rows = await screen.findAllByText(/successful · 2 failed/)
  expect(rows[0]).toHaveTextContent('26 successful')
  expect(rows[1]).toHaveTextContent('45 successful')
})

it('updates only the simulated rate at the hour and never includes it in saved group settings', async () => {
  const { save, get, post, patch, catalog } = await renderSettings()
  const row = within(screen.getByRole('group', { name: 'Alpha' }))
  const samples = await row.findByText(/40 successful · 2 failed/)
  const preview = row.getByText(/^Simulated success rate preview:/)
  vi.useFakeTimers({
    now: new Date('2026-12-15T09:59:58Z'),
    toFake: ['Date', 'setTimeout', 'clearTimeout'],
  })
  fireEvent(window, new Event('pageshow'))
  const before = preview.textContent
  expect(before).toMatch(/ (98\.\d{2}|99\.(?:[0-8]\d|90))%$/)
  get.mockClear()
  act(() => vi.advanceTimersByTime(1999))
  expect(preview.textContent).toBe(before)
  act(() => vi.advanceTimersByTime(1))
  expect(preview.textContent).not.toBe(before)
  expect(preview).toHaveTextContent(/ (98\.\d{2}|99\.(?:[0-8]\d|90))%$/)
  expect(samples).toHaveTextContent('40 successful · 2 failed')
  expect(save).toBeDisabled()
  expect(get).not.toHaveBeenCalled()
  expect(post).not.toHaveBeenCalled()
  expect(patch).not.toHaveBeenCalled()
  const after = preview.textContent
  click('Advanced settings · Alpha')
  change('Display Name (optional)', 'Revised')
  expect(preview.textContent).toBe(after)
  vi.useRealTimers()
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups).toEqual([
      { ...group, categoryName: 'Revised', enabled: true, models: ['local'] },
    ])
  )
})

it('switches one group between official and traffic without changing an existing hybrid group', async () => {
  const beta = { ...group, groupId: 'beta', categoryName: 'Beta' }
  const { save, catalog, post } = await renderSettings(
    [{ ...group, monitorMode: 'traffic', sourceId: undefined }, beta],
    [source],
    false,
    { models: Promise.resolve({ alpha: ['local'], beta: ['local'] }) }
  )
  const alpha = within(screen.getByRole('group', { name: 'Alpha' }))
  const official = alpha.getByRole('button', { name: 'Official source' })
  const traffic = alpha.getByRole('button', { name: 'Real traffic' })
  expect(traffic).toHaveAttribute('aria-pressed', 'true')
  expect(alpha.queryByLabelText('Official source')).toBeNull()
  fireEvent.click(official)
  expect(official).toHaveAttribute('aria-pressed', 'true')
  expect(traffic).toHaveAttribute('aria-pressed', 'false')
  expect(alpha.queryByLabelText('Traffic scope')).toBeNull()
  const select = alpha.getByLabelText('Official source')
  expect(select).toHaveAttribute('aria-invalid', 'true')
  fireEvent.change(select, { target: { value: source.id } })
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      monitorMode: 'official',
      sourceId: source.id,
    })
  )
  await waitFor(() => expect(traffic).toBeEnabled())
  fireEvent.click(traffic)
  expect(alpha.queryByLabelText('Official source')).toBeNull()
  fireEvent.change(alpha.getByLabelText('Traffic scope'), {
    target: { value: 'group' },
  })
  fireEvent.click(save)
  await waitFor(() =>
    expect(catalog.groups[0]).toMatchObject({
      monitorMode: 'traffic',
      trafficScope: 'group',
    })
  )
  expect(catalog.groups[0]).not.toHaveProperty('sourceId')
  expect(catalog.groups[1]).toMatchObject(beta)
  expect(post).not.toHaveBeenCalled()
})
