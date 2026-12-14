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

import { CHANNEL_FORM_DEFAULT_VALUES } from '@/features/channels/lib/channel-form'
import { channelFormSchema } from '@/features/channels/lib/channel-form-schema'
import { exportLogs } from '@/features/usage-logs/api'
import { buildDetailSegments } from '@/features/usage-logs/components/columns/detail-segments'
import type { UsageLog } from '@/features/usage-logs/data/schema'
import { getLogCsvRow } from '@/features/usage-logs/lib/export'
import { buildApiParams } from '@/features/usage-logs/lib/utils'

vi.mock('@/lib/auth-session', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/lib/auth-session')>()
  return {
    ...actual,
    getFreshAuthHeaders: vi.fn().mockResolvedValue({}),
  }
})

const identityT = (key: string) => key

function makeBaseChannelForm(type: number, baseUrl?: string) {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Test Channel',
    type,
    base_url: baseUrl ?? CHANNEL_FORM_DEFAULT_VALUES.base_url,
    key: 'sk-test-key',
    models: 'gpt-4o',
    group: ['default'],
    channel_source: 'official_pool',
    supply_cost_multiplier: 0.7,
  }
}

function makeBaseUsageLog(overrides: Partial<UsageLog> = {}): UsageLog {
  return {
    id: 1,
    user_id: 10,
    created_at: 1700000000,
    type: 2,
    content: '',
    username: 'alice',
    token_name: 'tok-1',
    model_name: 'gpt-4o',
    quota: 500000,
    prompt_tokens: 100,
    completion_tokens: 50,
    use_time: 1,
    is_stream: true,
    channel: 3,
    channel_name: 'Upstream',
    token_id: 1,
    group: 'grp_internal_slug',
    ip: '127.0.0.1',
    request_id: 'req-1',
    upstream_request_id: 'up-1',
    other: '',
    ...overrides,
  }
}

describe('Round 10 Batch B regressions', () => {
  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllGlobals()
  })

  it('channelFormSchema rejects retired and unknown channel types while accepting active and legacy video types', () => {
    expect(
      channelFormSchema.safeParse(makeBaseChannelForm(45, 'doubao-coding-plan'))
        .success
    ).toBe(true)
    expect(channelFormSchema.safeParse(makeBaseChannelForm(50)).success).toBe(
      true
    )
    expect(channelFormSchema.safeParse(makeBaseChannelForm(0)).success).toBe(
      false
    )
    expect(channelFormSchema.safeParse(makeBaseChannelForm(18)).success).toBe(
      false
    )
    expect(channelFormSchema.safeParse(makeBaseChannelForm(999)).success).toBe(
      false
    )
  })

  it('getLogCsvRow resolves localized group display names and handles auto', () => {
    const resolveGroup = (id: string) =>
      id === 'grp_internal_slug' ? 'Pro Tier' : id
    const row = getLogCsvRow(
      makeBaseUsageLog({ group: 'grp_internal_slug' }),
      false,
      identityT,
      resolveGroup
    )
    expect(row[3]).toBe('Pro Tier')

    const autoRow = getLogCsvRow(
      makeBaseUsageLog({ group: 'auto' }),
      false,
      identityT,
      resolveGroup
    )
    expect(autoRow[3]).toBe('Auto')
  })

  it('buildApiParams gates upstream_request_id behind isAdmin', () => {
    const userParams = buildApiParams({
      page: 1,
      pageSize: 20,
      searchParams: { upstreamRequestId: 'up-secret-123' },
      isAdmin: false,
    })
    expect(userParams.upstream_request_id).toBeUndefined()

    const adminParams = buildApiParams({
      page: 1,
      pageSize: 20,
      searchParams: { upstreamRequestId: 'up-secret-123' },
      isAdmin: true,
    })
    expect(adminParams.upstream_request_id).toBe('up-secret-123')
  })

  it('buildDetailSegments avoids admin-only fallback copy on customer tiered_expr logs', () => {
    const log = makeBaseUsageLog()
    const customerSegments = buildDetailSegments(
      log,
      { billing_mode: 'tiered_expr' },
      identityT,
      false,
      'en'
    )
    expect(customerSegments.map((s) => s.text)).toEqual(['Dynamic Pricing'])

    const customerTaskSegments = buildDetailSegments(
      log,
      { billing_mode: 'tiered_expr', is_task: true },
      identityT,
      false,
      'en'
    )
    expect(customerTaskSegments.map((s) => s.text)).toEqual(['Dynamic Pricing'])

    const adminSegments = buildDetailSegments(
      log,
      { billing_mode: 'tiered_expr' },
      identityT,
      true,
      'en'
    )
    expect(adminSegments.map((s) => s.text)).toEqual([
      'Dynamic Pricing · Special billing expression',
    ])
  })

  it('exportLogs reports truncated metadata and rejects count mismatches', async () => {
    const encoder = new TextEncoder()
    const makeStream = (lines: string[]) =>
      new ReadableStream<Uint8Array>({
        start(controller) {
          controller.enqueue(encoder.encode(`${lines.join('\n')}\n`))
          controller.close()
        },
      })

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValueOnce(
        new Response(
          makeStream([
            JSON.stringify(makeBaseUsageLog({ id: 1 })),
            JSON.stringify({
              success: true,
              data: { count: 1, truncated: true, max_rows: 100000 },
            }),
          ]),
          { status: 200 }
        )
      )
    )

    const seen: number[] = []
    const res = await exportLogs({}, false, {
      signal: new AbortController().signal,
      onLog: (row) => seen.push(row.id),
    })
    expect(seen).toEqual([1])
    expect(res).toEqual({ count: 1, truncated: true, maxRows: 100000 })

    vi.stubGlobal(
      'fetch',
      vi.fn().mockResolvedValueOnce(
        new Response(
          makeStream([
            JSON.stringify(makeBaseUsageLog({ id: 1 })),
            JSON.stringify({
              success: true,
              data: { count: 2 },
            }),
          ]),
          { status: 200 }
        )
      )
    )

    await expect(
      exportLogs({}, false, {
        signal: new AbortController().signal,
        onLog: () => {},
      })
    ).rejects.toBeTruthy()
  })
})
