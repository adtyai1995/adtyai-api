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
import { act, renderHook } from '@testing-library/react'
import type { UseFormReturn } from 'react-hook-form'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { useChannelModelsActions } from '../components/drawers/use-channel-models-actions'
import { CHANNEL_TYPE_ADVANCED_CUSTOM, type ChannelFormValues } from '../lib'

const { fetchModelsMock, fetchUpstreamModelsMock } = vi.hoisted(() => ({
  fetchModelsMock: vi.fn(),
  fetchUpstreamModelsMock: vi.fn(),
}))

vi.mock('../api', () => ({
  fetchModels: (...args: unknown[]) => fetchModelsMock(...args),
  fetchUpstreamModels: (...args: unknown[]) => fetchUpstreamModelsMock(...args),
}))

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string) => key }),
}))

vi.mock('@/hooks/use-copy-to-clipboard', () => ({
  useCopyToClipboard: () => ({ copyToClipboard: vi.fn() }),
}))

function createMockForm(type: number): UseFormReturn<ChannelFormValues> {
  return {
    getValues: vi.fn((name?: string) => (name === 'type' ? type : '')),
    setValue: vi.fn(),
    setError: vi.fn(),
  } as unknown as UseFormReturn<ChannelFormValues>
}

describe('useChannelModelsActions AdvancedCustom edit preview key', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    fetchModelsMock.mockResolvedValue({ success: true, data: ['model-a'] })
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('forwards an explicit key during AdvancedCustom edit preview and omits blank keys', async () => {
    const form = createMockForm(CHANNEL_TYPE_ADVANCED_CUSTOM)
    const { result, rerender } = renderHook(
      ({ previewKey }: { previewKey?: string }) =>
        useChannelModelsActions({
          open: true,
          isEditing: true,
          channelId: 42,
          savedChannelType: CHANNEL_TYPE_ADVANCED_CUSTOM,
          form,
          currentType: CHANNEL_TYPE_ADVANCED_CUSTOM,
          currentBaseUrl: 'https://custom.example.com',
          currentAdvancedCustom: '{"routes":[]}',
          currentHeaderOverride: '',
          currentProxy: '',
          previewKey,
          previewModels: true,
          canEditSensitive: true,
          canOperateChannel: true,
          hasChannelData: true,
          currentModelsArray: [],
          allModelsList: [],
          basicModels: [],
          pluginExtensions: [],
          allTaskPlugins: [],
          modelMappingEntries: [],
          focusFieldError: vi.fn(),
        }),
      {
        initialProps: {
          previewKey: 'sk-explicit-override' as string | undefined,
        },
      }
    )

    await act(async () => {
      await result.current.handleFetchModels()
    })

    expect(fetchModelsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        type: CHANNEL_TYPE_ADVANCED_CUSTOM,
        channel_id: 42,
        key: 'sk-explicit-override',
      })
    )

    rerender({ previewKey: '   ' })

    await act(async () => {
      await result.current.handleFetchModels()
    })

    expect(fetchModelsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        type: CHANNEL_TYPE_ADVANCED_CUSTOM,
        channel_id: 42,
        key: undefined,
      })
    )
  })

  it('omits channel_id when converting an existing non-AdvancedCustom channel to AdvancedCustom before save', async () => {
    const form = createMockForm(CHANNEL_TYPE_ADVANCED_CUSTOM)
    const { result } = renderHook(() =>
      useChannelModelsActions({
        open: true,
        isEditing: true,
        channelId: 42,
        savedChannelType: 1,
        form,
        currentType: CHANNEL_TYPE_ADVANCED_CUSTOM,
        currentBaseUrl: 'https://custom.example.com',
        currentAdvancedCustom: '{"routes":[]}',
        currentHeaderOverride: '',
        currentProxy: '',
        previewKey: 'sk-converted',
        previewModels: true,
        canEditSensitive: true,
        canOperateChannel: true,
        hasChannelData: true,
        currentModelsArray: [],
        allModelsList: [],
        basicModels: [],
        pluginExtensions: [],
        allTaskPlugins: [],
        modelMappingEntries: [],
        focusFieldError: vi.fn(),
      })
    )

    await act(async () => {
      await result.current.handleFetchModels()
    })

    expect(fetchModelsMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        type: CHANNEL_TYPE_ADVANCED_CUSTOM,
        channel_id: undefined,
        key: 'sk-converted',
      })
    )
  })

  it('omits unchanged redacted fields when previewing an existing AdvancedCustom channel', async () => {
    const form = createMockForm(CHANNEL_TYPE_ADVANCED_CUSTOM)
    const baseline = {
      base_url: 'https://custom.example.com',
      advanced_custom:
        '{"advanced_routes":[{"incoming_path":"/v1/models","upstream_path":"/v1/models","auth":{"type":"header","name":"Authorization","value":"[redacted]"}}]}',
      header_override: '{"X-Api-Key":"[redacted]"}',
      proxy: 'http://[redacted]@proxy.example.com:8080',
    }
    const { result, rerender } = renderHook(
      ({ currentBaseUrl }: { currentBaseUrl: string }) =>
        useChannelModelsActions({
          open: true,
          isEditing: true,
          channelId: 42,
          savedChannelType: CHANNEL_TYPE_ADVANCED_CUSTOM,
          savedPreviewBaseline: baseline,
          form,
          currentType: CHANNEL_TYPE_ADVANCED_CUSTOM,
          currentBaseUrl,
          currentAdvancedCustom: baseline.advanced_custom,
          currentHeaderOverride: baseline.header_override,
          currentProxy: baseline.proxy,
          previewKey: '',
          previewModels: true,
          canEditSensitive: true,
          canOperateChannel: true,
          hasChannelData: true,
          currentModelsArray: [],
          allModelsList: [],
          basicModels: [],
          pluginExtensions: [],
          allTaskPlugins: [],
          modelMappingEntries: [],
          focusFieldError: vi.fn(),
        }),
      {
        initialProps: { currentBaseUrl: baseline.base_url },
      }
    )

    await act(async () => {
      await result.current.handleFetchModels()
    })

    expect(fetchModelsMock).toHaveBeenLastCalledWith({
      type: CHANNEL_TYPE_ADVANCED_CUSTOM,
      channel_id: 42,
      key: undefined,
      base_url: undefined,
      advanced_custom: undefined,
      header_override: undefined,
      proxy: undefined,
    })

    rerender({ currentBaseUrl: 'https://override.example.com' })

    await act(async () => {
      await result.current.handleFetchModels()
    })

    expect(fetchModelsMock).toHaveBeenLastCalledWith({
      type: CHANNEL_TYPE_ADVANCED_CUSTOM,
      channel_id: 42,
      key: undefined,
      base_url: 'https://override.example.com',
      advanced_custom: undefined,
      header_override: undefined,
      proxy: undefined,
    })
  })
})
