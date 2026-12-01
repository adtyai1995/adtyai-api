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
import { afterEach, describe, expect, it, vi } from 'vitest'

import {
  fetchPluginIconDataUri,
  MAX_PLUGIN_ICON_BYTES,
} from '../lib/plugin-icon-file'
import {
  fetchPluginSourceText,
  MAX_PLUGIN_SOURCE_BYTES,
  type PluginSourceFetchError,
} from '../lib/plugin-url'

function createChunkedResponse(
  chunks: Uint8Array[],
  headers?: HeadersInit
): Response {
  const stream = new ReadableStream<Uint8Array>({
    start(controller) {
      for (const chunk of chunks) {
        controller.enqueue(chunk)
      }
      controller.close()
    },
  })
  return new Response(stream, { status: 200, headers })
}

describe('task-plugins external fetch hardening', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
  })

  it('sends omit credentials, no-referrer, and timeout signal when fetching plugin source', async () => {
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValue(new Response('export default {}', { status: 200 }))

    const source = await fetchPluginSourceText(
      'https://example.com/plugin.js',
      fetchMock
    )

    expect(source).toBe('export default {}')
    expect(fetchMock).toHaveBeenCalledTimes(1)
    const init = fetchMock.mock.calls[0]?.[1]
    expect(init?.credentials).toBe('omit')
    expect(init?.referrerPolicy).toBe('no-referrer')
    expect(init?.signal).toBeInstanceOf(AbortSignal)
  })

  it('rejects oversized streamed plugin sources even without Content-Length', async () => {
    const half = new Uint8Array(Math.floor(MAX_PLUGIN_SOURCE_BYTES / 2) + 64)
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValue(createChunkedResponse([half, half]))

    await expect(
      fetchPluginSourceText('https://example.com/huge.js', fetchMock)
    ).rejects.toMatchObject<Partial<PluginSourceFetchError>>({
      reason: 'too_large',
    })
  })

  it('fails closed when an expected icon sha256 exists and crypto.subtle is unavailable', async () => {
    const svg = new TextEncoder().encode('<svg></svg>')
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValue(createChunkedResponse([svg]))

    vi.stubGlobal('crypto', { randomUUID: crypto.randomUUID.bind(crypto) })

    const result = await fetchPluginIconDataUri(
      'https://example.com/icon.svg',
      {
        sha256: 'a'.repeat(64),
        fetchImpl: fetchMock,
      }
    )

    expect(result).toBeNull()
    const init = fetchMock.mock.calls[0]?.[1]
    expect(init?.credentials).toBe('omit')
    expect(init?.referrerPolicy).toBe('no-referrer')
    expect(init?.signal).toBeInstanceOf(AbortSignal)
  })

  it('drops oversized streamed plugin icons without Content-Length', async () => {
    const chunk = new Uint8Array(Math.floor(MAX_PLUGIN_ICON_BYTES / 2) + 16)
    const fetchMock = vi
      .fn<typeof fetch>()
      .mockResolvedValue(createChunkedResponse([chunk, chunk]))

    const result = await fetchPluginIconDataUri(
      'https://example.com/icon.png',
      { fetchImpl: fetchMock }
    )

    expect(result).toBeNull()
  })
})
