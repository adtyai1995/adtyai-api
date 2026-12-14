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
import {
  AxiosError,
  type AxiosInstance,
  type InternalAxiosRequestConfig,
} from 'axios'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import { isValidOptionalHttpsUrl } from '@/features/reseller/admin/lib/sites'
import { logout } from '@/lib/api'
import { refreshAuthentication } from '@/lib/auth-session'
import { api } from '@/lib/http-client'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { useAuthStore, type AuthBundle } from '@/stores/auth-store'

const { createdClients } = vi.hoisted(() => ({
  createdClients: [] as AxiosInstance[],
}))

vi.mock('axios', async (importOriginal) => {
  const actual = await importOriginal<typeof import('axios')>()
  const originalCreate = actual.default.create.bind(actual.default)
  actual.default.create = ((...args: Parameters<typeof originalCreate>) => {
    const client = originalCreate(...args)
    createdClients.push(client)
    return client
  }) as typeof actual.default.create
  return {
    ...actual,
    default: actual.default,
  }
})

function makeBundle(id: number, username: string, sid: string): AuthBundle {
  return {
    access_token: `tok-${sid}`,
    token_type: 'Bearer',
    access_expires_at: Math.floor(Date.now() / 1000) + 900,
    user: {
      id,
      username,
      email: `${username}@example.com`,
      role: 1,
    },
    session: {
      sid,
      current: true,
      login_method: 'password',
      ip: '127.0.0.1',
      user_agent: 'vitest',
      created_at: 1700000000,
      last_active_at: 1700000000,
      expires_at: 1800000000,
    },
  }
}

describe('Round 9 Batch C regressions', () => {
  const originalAdapters = new Map<
    AxiosInstance,
    AxiosInstance['defaults']['adapter']
  >()
  const originalFetch = globalThis.fetch

  beforeEach(() => {
    useAuthStore.getState().auth.reset('complete')
    originalAdapters.clear()
    for (const client of createdClients) {
      originalAdapters.set(client, client.defaults.adapter)
    }
  })

  afterEach(() => {
    for (const [client, adapter] of originalAdapters.entries()) {
      client.defaults.adapter = adapter
    }
    globalThis.fetch = originalFetch
    useAuthStore.getState().auth.reset('complete')
    vi.restoreAllMocks()
  })

  it('logout on 409 AUTH_SESSION_MISMATCH never refreshes into another account and revokes stale sid without cookies (R9-P1-10)', async () => {
    useAuthStore.getState().auth.setBundle(makeBundle(1, 'alice', 'sid-a'))
    const apiAdapter = vi.fn(async (config: InternalAxiosRequestConfig) => {
      throw new AxiosError('Conflict', 'ERR_BAD_REQUEST', config, undefined, {
        status: 409,
        statusText: 'Conflict',
        headers: {},
        config,
        data: {
          success: false,
          code: 'AUTH_SESSION_MISMATCH',
          message: 'Session mismatch',
        },
      })
    })
    api.defaults.adapter = apiAdapter as never

    const fetchMock = vi.fn(
      async () => new Response(JSON.stringify({ success: true }))
    )
    globalThis.fetch = fetchMock as typeof globalThis.fetch

    const result = await logout()
    expect(result.success).toBe(true)
    expect(apiAdapter).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledTimes(1)
    expect(fetchMock).toHaveBeenCalledWith(
      '/api/user/auth/logout',
      expect.objectContaining({
        method: 'POST',
        credentials: 'omit',
        headers: expect.objectContaining({
          Authorization: 'Bearer tok-sid-a',
          'X-Auth-Session': 'sid-a',
        }),
      })
    )
  })

  it('refreshAuthentication returns out_of_sync on 409 AUTH_SESSION_MISMATCH without retrying stripped sid (R9-P1-10)', async () => {
    useAuthStore.getState().auth.setBundle(makeBundle(1, 'alice', 'sid-a'))
    const refreshSpy = vi.fn(async (config: InternalAxiosRequestConfig) => {
      throw new AxiosError('Conflict', 'ERR_BAD_REQUEST', config, undefined, {
        status: 409,
        statusText: 'Conflict',
        headers: {},
        config,
        data: {
          success: false,
          code: 'AUTH_SESSION_MISMATCH',
          message: 'Session mismatch',
        },
      })
    })
    for (const client of createdClients) {
      if (client !== api) {
        client.defaults.adapter = refreshSpy as never
      }
    }

    const outcome = await refreshAuthentication()
    expect(outcome).toEqual({
      kind: 'out_of_sync',
      code: 'AUTH_SESSION_MISMATCH',
    })
    expect(refreshSpy).toHaveBeenCalledTimes(1)
    expect(useAuthStore.getState().auth.user).toBeNull()
    expect(useAuthStore.getState().auth.session).toBeNull()
  })

  it('reports a temporary refresh outage rather than revoking ticket access', async () => {
    useAuthStore.getState().auth.setBundle(makeBundle(1, 'alice', 'sid-a'))
    for (const client of createdClients) {
      client.defaults.adapter = async (config) => {
        const status = client === api ? 401 : 503
        throw new AxiosError('Unavailable', undefined, config, undefined, {
          config,
          status,
          statusText: '',
          headers: {},
          data: { success: false },
        })
      }
    }
    const error = await api
      .get('/api/adty/tickets')
      .catch((cause: unknown) => cause)
    expect(getServerErrorStatus(error)).toBe(503)
    expect(useAuthStore.getState().auth.session?.sid).toBe('sid-a')
  })

  it('http-client 401 retry never replays account A request under account B refreshed session (R9-P1-10)', async () => {
    useAuthStore.getState().auth.setBundle(makeBundle(1, 'alice', 'sid-a'))
    const apiSpy = vi.fn(async (config: InternalAxiosRequestConfig) => {
      throw new AxiosError(
        'Unauthorized',
        'ERR_BAD_REQUEST',
        config,
        undefined,
        {
          status: 401,
          statusText: 'Unauthorized',
          headers: {},
          config,
          data: { success: false, message: 'Unauthorized' },
        }
      )
    })
    const refreshSpy = vi.fn(async (config: InternalAxiosRequestConfig) => ({
      status: 200,
      statusText: 'OK',
      headers: {},
      config,
      data: {
        success: true,
        data: makeBundle(2, 'bob', 'sid-b'),
      },
    }))
    api.defaults.adapter = apiSpy as never
    for (const client of createdClients) {
      if (client !== api) {
        client.defaults.adapter = refreshSpy as never
      }
    }

    await expect(
      api.post('/api/user/self', { demo: true }, { skipErrorHandler: true })
    ).rejects.toThrow()
    // Initial call happened once; MUST NOT replay under bob's refreshed token!
    expect(apiSpy).toHaveBeenCalledTimes(1)
    expect(refreshSpy).toHaveBeenCalledTimes(1)
    expect(useAuthStore.getState().auth.user).toBeNull()
  })

  it('admin site docs_url validation enforces https:// only (R9-P2-10)', () => {
    expect(isValidOptionalHttpsUrl('')).toBe(true)
    expect(isValidOptionalHttpsUrl('https://docs.partner.org/guide')).toBe(true)
    expect(isValidOptionalHttpsUrl('http://docs.partner.org/guide')).toBe(false)
    expect(isValidOptionalHttpsUrl('javascript:alert(1)')).toBe(false)
  })
})
