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
  parseGroups,
  serializeGroups,
  sortSelectableModels,
} from '../content/model-probe-types'

describe('model probe choices', () => {
  it('uses traffic for legacy data and keeps a custom platform and the first model on save', () => {
    const groups = parseGroups(
      '[{"categoryName":"Legacy","platform":"private-ai","models":["local"]}]'
    )
    expect(serializeGroups(groups, new Map())).toEqual([
      {
        categoryName: 'Legacy',
        platform: 'private-ai',
        probeModel: 'local',
        models: ['local'],
        enabled: true,
        monitorMode: 'traffic',
        trafficScope: 'model',
      },
    ])
  })
  it('uses group scope for legacy groups that have no primary model', () => {
    const groups = parseGroups([{ categoryName: 'Legacy', models: [] }])
    expect(groups[0].trafficScope).toBe('group')
    expect(serializeGroups(groups, new Map())[0]).toMatchObject({
      monitorMode: 'traffic',
      trafficScope: 'group',
      models: [],
    })
  })
  it('excludes models from another group and obsolete selections', () => {
    expect(
      sortSelectableModels(
        { current: ['local-model'], other: ['other-model'] },
        'current',
        'stale-model'
      )
    ).toEqual(['local-model'])
  })
})
