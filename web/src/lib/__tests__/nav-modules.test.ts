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
  HEADER_NAV_DEFAULT,
  parseHeaderNavModules as parseAdminHeaderNavModules,
} from '@/features/system-settings/maintenance/config'
import { parseHeaderNavModulesFromStatus } from '@/lib/nav-modules'

describe('header nav modules retired keys', () => {
  it('omits retired about and rankings keys from defaults and parsed configs', () => {
    expect('about' in HEADER_NAV_DEFAULT).toBe(false)
    expect('rankings' in HEADER_NAV_DEFAULT).toBe(false)

    const legacyRaw = JSON.stringify({
      home: true,
      console: false,
      docs: true,
      about: false,
      rankings: { enabled: true, requireAuth: false },
      pricing: { enabled: true, requireAuth: true },
    })

    const adminParsed = parseAdminHeaderNavModules(legacyRaw)
    expect('about' in adminParsed).toBe(false)
    expect('rankings' in adminParsed).toBe(false)
    expect(adminParsed.console).toBe(false)
    expect(adminParsed.pricing).toEqual({ enabled: true, requireAuth: true })

    const runtimeParsed = parseHeaderNavModulesFromStatus({
      HeaderNavModules: legacyRaw,
    })
    expect('about' in runtimeParsed).toBe(false)
    expect('rankings' in runtimeParsed).toBe(false)
    expect(runtimeParsed.console).toBe(false)
    expect(runtimeParsed.pricing).toEqual({ enabled: true, requireAuth: true })
  })
})
