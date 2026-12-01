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
import { describe, expect, it } from 'vitest'

import {
  CHANNEL_PROVIDER_PRESENTATION,
  CHANNEL_TYPE_OPTIONS,
  CHANNEL_TYPES,
  MODEL_FETCHABLE_TYPES,
} from '../constants'
import { getChannelTypeIcon, getChannelTypeLabel } from '../lib/channel-utils'

describe('channel type catalog alignment (P1-13)', () => {
  it('enables upstream model discovery for Zhipu GLM and VolcEngine channels', () => {
    expect(MODEL_FETCHABLE_TYPES.has(64)).toBe(true)
    expect(MODEL_FETCHABLE_TYPES.has(45)).toBe(true)
  })

  it('removes retired MjProxyPlus (5) from channel types, options, and labels', () => {
    expect(5 in CHANNEL_TYPES).toBe(false)
    expect(CHANNEL_TYPE_OPTIONS.some((option) => option.value === 5)).toBe(
      false
    )
    expect(CHANNEL_PROVIDER_PRESENTATION[5]).toBeUndefined()
    expect(getChannelTypeLabel(5)).toBe('Unknown')
  })

  it('includes active backend channel types xAI (48), vLLM (62), and SGLang (63)', () => {
    const activeAdditions = [
      { id: 48, label: 'xAI', icon: 'XAI' },
      { id: 64, label: 'Zhipu GLM', icon: 'Zhipu' },
      { id: 62, label: 'vLLM', icon: 'Vllm' },
      { id: 63, label: 'SGLang', icon: 'SGLang' },
    ] as const

    for (const item of activeAdditions) {
      expect(CHANNEL_TYPES[item.id]).toBe(item.label)
      expect(
        CHANNEL_TYPE_OPTIONS.find((option) => option.value === item.id)
      ).toEqual({
        value: item.id,
        label: item.label,
      })
      expect(
        CHANNEL_PROVIDER_PRESENTATION[item.id]?.descriptionKey
      ).toBeTruthy()
      expect(getChannelTypeLabel(item.id)).toBe(item.label)
      expect(getChannelTypeIcon(item.id)).toBe(item.icon)
    }
  })

  it('keeps historical video channel types (50/51/52/54) readable in labels without exposing them in creation pickers', () => {
    const legacyTypes = [
      { id: 50, label: 'Kling' },
      { id: 51, label: 'Jimeng' },
      { id: 52, label: 'Vidu' },
      { id: 54, label: 'Doubao' },
    ] as const

    for (const item of legacyTypes) {
      expect(item.id in CHANNEL_TYPES).toBe(false)
      expect(
        CHANNEL_TYPE_OPTIONS.some((option) => option.value === item.id)
      ).toBe(false)
      expect(getChannelTypeLabel(item.id)).toBe(item.label)
    }
  })
})
