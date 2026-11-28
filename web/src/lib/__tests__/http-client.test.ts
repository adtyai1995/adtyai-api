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
import { AxiosHeaders, type InternalAxiosRequestConfig } from 'axios'
import { afterEach, describe, expect, it, vi } from 'vitest'

import { api } from '../http-client'

describe('http-client in-flight GET deduplication', () => {
  const originalAdapter = api.defaults.adapter

  afterEach(() => {
    api.defaults.adapter = originalAdapter
  })

  function installDeferredAdapter() {
    const pending: Array<{
      config: InternalAxiosRequestConfig
      resolve: (value: unknown) => void
    }> = []
    const adapter = vi.fn(
      (config: InternalAxiosRequestConfig) =>
        new Promise((resolve) => {
          pending.push({ config, resolve })
        })
    )
    api.defaults.adapter = adapter as never
    return {
      adapter,
      flushAll: () => {
        for (const item of pending) {
          item.resolve({
            data: { success: true, data: {} },
            status: 200,
            statusText: 'OK',
            headers: {},
            config: item.config,
          })
        }
      },
    }
  }

  it('deduplicates concurrent plain GET requests with identical URL and params', async () => {
    const { adapter, flushAll } = installDeferredAdapter()

    const first = api.get('/api/test/dedup', { params: { page: 1 } })
    const second = api.get('/api/test/dedup', { params: { page: 1 } })

    expect(first).toBe(second)
    await vi.waitFor(() => expect(adapter).toHaveBeenCalledTimes(1))
    flushAll()
    await Promise.all([first, second])
  })

  it('skips deduplication when signal, responseType, custom headers, or disableDuplicate is provided', async () => {
    const { adapter, flushAll } = installDeferredAdapter()
    const controller = new AbortController()

    const reqBase = api.get('/api/test/bypass')
    const reqSignal = api.get('/api/test/bypass', { signal: controller.signal })
    const reqBlob = api.get('/api/test/bypass', { responseType: 'blob' })
    const reqHeaders = api.get('/api/test/bypass', {
      headers: { 'X-Custom-Header': '1' },
    })
    const reqAxiosHeaders = api.get('/api/test/bypass', {
      headers: new AxiosHeaders({ 'X-Trace': 'abc' }),
    })
    const reqDisabled = api.get('/api/test/bypass', { disableDuplicate: true })

    expect(reqSignal).not.toBe(reqBase)
    expect(reqBlob).not.toBe(reqBase)
    expect(reqHeaders).not.toBe(reqBase)
    expect(reqAxiosHeaders).not.toBe(reqBase)
    expect(reqDisabled).not.toBe(reqBase)

    await vi.waitFor(() => expect(adapter).toHaveBeenCalledTimes(6))
    flushAll()
    await Promise.all([
      reqBase,
      reqSignal,
      reqBlob,
      reqHeaders,
      reqAxiosHeaders,
      reqDisabled,
    ])
  })
})
