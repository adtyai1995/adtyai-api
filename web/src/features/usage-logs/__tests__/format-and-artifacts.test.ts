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
  clearLogOtherCache,
  getCacheWriteTokens,
  getLogOtherCacheSize,
  LOG_OTHER_CACHE_MAX_SIZE,
  parseLogOther,
  renderLogContent,
  renderAuditContent,
} from '../lib/format'
import {
  parseLegacyAudioClips,
  parseTaskArtifactsResponse,
  TaskArtifactApiError,
} from '../lib/task-artifacts'

const VALID_ACCESS_TOKEN = 'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmno12'

describe('parseLogOther bounded LRU cache', () => {
  afterEach(() => {
    clearLogOtherCache()
    vi.restoreAllMocks()
  })

  it('returns cached object on repeated identical payloads', () => {
    const payload = JSON.stringify({ group: 'vip', cache_tokens: 120 })
    const parseSpy = vi.spyOn(JSON, 'parse')

    const first = parseLogOther(payload)
    const second = parseLogOther(payload)

    expect(first).toEqual({ group: 'vip', cache_tokens: 120 })
    expect(second).toBe(first)
    expect(parseSpy).toHaveBeenCalledTimes(1)
  })

  it('evicts least-recently-used entries once the cache exceeds its bound', () => {
    const parseSpy = vi.spyOn(JSON, 'parse')
    const firstPayload = JSON.stringify({ request_path: '/v1/item/0' })
    parseLogOther(firstPayload)

    for (let i = 1; i <= LOG_OTHER_CACHE_MAX_SIZE; i += 1) {
      parseLogOther(JSON.stringify({ request_path: `/v1/item/${i}` }))
    }

    expect(getLogOtherCacheSize()).toBe(LOG_OTHER_CACHE_MAX_SIZE)
    const callsBefore = parseSpy.mock.calls.length
    // Oldest entry was evicted, so parsing it again invokes JSON.parse.
    parseLogOther(firstPayload)
    expect(parseSpy.mock.calls.length).toBe(callsBefore + 1)
  })

  it('caches null on malformed JSON without throwing', () => {
    const errorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    expect(parseLogOther('{invalid')).toBeNull()
    expect(parseLogOther('{invalid')).toBeNull()
    expect(errorSpy).toHaveBeenCalledTimes(1)
  })
})

describe('getCacheWriteTokens', () => {
  it('includes 12h cache creation tokens alongside 5m and 1h tiers', () => {
    expect(
      getCacheWriteTokens({
        cache_creation_tokens_5m: 100,
        cache_creation_tokens_1h: 250,
        cache_creation_tokens_12h: 400,
      })
    ).toBe(750)
  })

  it('handles standalone 12h cache creation tokens', () => {
    expect(
      getCacheWriteTokens({
        cache_creation_tokens_12h: 600,
      })
    ).toBe(600)
  })

  it('preserves aggregate cache_creation_tokens when 30m+12h total exceeds split sum', () => {
    expect(
      getCacheWriteTokens({
        cache_creation_tokens: 900,
        cache_creation_tokens_12h: 400,
      })
    ).toBe(900)
  })

  it('falls back to legacy cache_creation_tokens when split fields are absent', () => {
    expect(getCacheWriteTokens({ cache_creation_tokens: 320 })).toBe(320)
    expect(getCacheWriteTokens(null)).toBe(0)
  })
})

describe('task-artifacts whitelist validation', () => {
  it('accepts valid plugin artifacts and legacy content URLs', () => {
    const validUrl = `https://cdn.example.com/v1/tasks/task_1/artifacts/out-video.mp4/content?access=${VALID_ACCESS_TOKEN}`
    const projection = parseTaskArtifactsResponse({
      success: true,
      data: {
        artifacts: [
          {
            key: 'out-video.mp4',
            type: 'video',
            mime_type: 'video/mp4',
            content_url: validUrl,
          },
        ],
        legacy_content_url: validUrl,
      },
    })

    expect(projection.artifacts).toHaveLength(1)
    expect(projection.artifacts[0]?.content_url).toBe(validUrl)
    expect(projection.legacyContentUrl).toBe(validUrl)
  })

  it('rejects non-whitelisted URLs, invalid access tokens, credentials, hashes, and duplicate keys', () => {
    const invalidUrls = [
      `javascript:alert(1)`,
      `https://user:pass@cdn.example.com/v1/tasks/t1/artifacts/a/content?access=${VALID_ACCESS_TOKEN}`,
      `https://cdn.example.com/v1/tasks/t1/artifacts/a/content?access=${VALID_ACCESS_TOKEN}#frag`,
      `https://cdn.example.com/v1/tasks/t1/artifacts/a/content?access=short`,
      `https://cdn.example.com/v1/tasks/t1/artifacts/a/content?access=${VALID_ACCESS_TOKEN}&extra=1`,
      `https://cdn.example.com/other/path?access=${VALID_ACCESS_TOKEN}`,
    ]

    for (const contentUrl of invalidUrls) {
      expect(() =>
        parseTaskArtifactsResponse({
          success: true,
          data: {
            artifacts: [
              {
                key: 'file-1',
                type: 'image',
                content_url: contentUrl,
              },
            ],
          },
        })
      ).toThrow(TaskArtifactApiError)
    }

    const validUrl = `https://cdn.example.com/v1/tasks/t1/artifacts/a/content?access=${VALID_ACCESS_TOKEN}`
    expect(() =>
      parseTaskArtifactsResponse({
        success: true,
        data: {
          artifacts: [
            { key: 'dup', type: 'image', content_url: validUrl },
            { key: 'dup', type: 'image', content_url: validUrl },
          ],
        },
      })
    ).toThrow(TaskArtifactApiError)
  })

  it('filters legacy Suno audio clips to safe http/https URLs only', () => {
    const clips = parseLegacyAudioClips([
      {
        id: '1',
        title: 'Safe Track',
        audio_url: 'https://audio.example.com/track.mp3',
        image_url: 'javascript:alert(1)',
        image_large_url: 'https://img.example.com/cover.png',
      },
      {
        id: '2',
        title: 'Blocked Track',
        audio_url: 'javascript:alert(1)',
      },
    ])

    expect(clips).toHaveLength(1)
    expect(clips[0]?.audio_url).toBe('https://audio.example.com/track.mp3')
    expect(clips[0]?.image_url).toBeUndefined()
    expect(clips[0]?.image_large_url).toBe('https://img.example.com/cover.png')
  })
})

it('uses neutral labels for both historical and structured financial logs', () => {
  const translate = (key: string) => key
  expect(
    renderAuditContent({ op: { action: 'adty.topup.refund.apply' } }, translate)
  ).toBe('Operation audit')
  expect(renderLogContent(null, translate, '退款已完成')).toBe(
    'Balance adjustment'
  )
  expect(
    renderLogContent(
      { content_parts: [{ key: 'Async task refund' }] },
      translate
    )
  ).toBe('Balance adjustment')
  expect(renderLogContent(null, translate, 'Top-up')).toBe('Top-up')
})
