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

import type { Channel } from '../../types'
import {
  CHANNEL_FORM_DEFAULT_VALUES,
  channelFormSchema,
  transformChannelToFormDefaults,
  transformFormDataToCreatePayload,
  transformFormDataToUpdatePayload,
  type ChannelFormValues,
} from '../channel-form'

function validForm(): ChannelFormValues {
  return {
    ...CHANNEL_FORM_DEFAULT_VALUES,
    name: 'Official pool',
    models: 'gpt-4o',
    key: 'sk-test',
    channel_source: 'official_pool',
    supply_cost_multiplier: 0.7,
  }
}

describe('channel source and supply cost contract', () => {
  it('requires a manually selected source and supply cost', () => {
    for (const patch of [
      { channel_source: '' },
      { channel_source: undefined },
      { supply_cost_multiplier: null },
      { supply_cost_multiplier: undefined },
    ]) {
      expect(
        channelFormSchema.safeParse({ ...validForm(), ...patch }).success
      ).toBe(false)
    }
  })

  it('keeps new and historical missing source and cost empty', () => {
    expect(CHANNEL_FORM_DEFAULT_VALUES.channel_source).toBeUndefined()
    expect(CHANNEL_FORM_DEFAULT_VALUES.supply_cost_multiplier).toBeUndefined()
    const defaults = transformChannelToFormDefaults({
      name: 'Legacy channel',
      type: 1,
      models: 'gpt-4o',
      channel_info: { multi_key_mode: 'random' },
      channel_source: null,
      supply_cost_multiplier: null,
    } as Channel)
    expect(defaults.channel_source).toBeUndefined()
    expect(defaults.supply_cost_multiplier).toBeUndefined()
    expect(channelFormSchema.safeParse(defaults).success).toBe(false)
  })

  it.each(['official_pool', 'upstream_relay'] as const)(
    'preserves an explicitly entered zero cost for %s in create and update payloads',
    (source) => {
      const form = {
        ...validForm(),
        channel_source: source,
        supply_cost_multiplier: 0,
      }
      expect(channelFormSchema.safeParse(form).success).toBe(true)
      for (const payload of [
        transformFormDataToCreatePayload(form).channel,
        transformFormDataToUpdatePayload(form, 1),
      ]) {
        expect(payload.channel_source).toBe(source)
        expect(payload.supply_cost_multiplier).toBe(0)
        expect(payload).not.toHaveProperty('priority')
        expect(payload).not.toHaveProperty('weight')
      }
    }
  )

  it('does not invent a cost in unvalidated payloads', () => {
    const form = { ...validForm(), supply_cost_multiplier: undefined }
    expect(
      transformFormDataToCreatePayload(form).channel.supply_cost_multiplier
    ).toBeNull()
    expect(
      transformFormDataToUpdatePayload(form, 1).supply_cost_multiplier
    ).toBeNull()
  })

  it.each([-0.1, 0.1234, Infinity, Number.NaN])(
    'rejects invalid multiplier %s',
    (cost) => {
      expect(
        channelFormSchema.safeParse({
          ...validForm(),
          supply_cost_multiplier: cost,
        }).success
      ).toBe(false)
    }
  )
})
