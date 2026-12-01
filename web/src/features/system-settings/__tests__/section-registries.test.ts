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
  OPERATIONS_SECTION_IDS as LIB_OPERATIONS_SECTION_IDS,
  SECURITY_DEFAULT_SECTION as LIB_SECURITY_DEFAULT_SECTION,
  SECURITY_SECTION_IDS as LIB_SECURITY_SECTION_IDS,
} from '@/lib/system-settings-sections'

import { OPERATIONS_SECTION_IDS } from '../operations/section-registry'
import {
  SECURITY_DEFAULT_SECTION,
  SECURITY_SECTION_IDS,
} from '../security/section-registry'

describe('system-settings security and operations section registries', () => {
  it('removes retired rate-limit and user-limits sections and defaults security to ssrf', () => {
    expect(SECURITY_DEFAULT_SECTION).toBe('ssrf')
    expect(LIB_SECURITY_DEFAULT_SECTION).toBe('ssrf')
    expect([...SECURITY_SECTION_IDS]).toEqual(['ssrf', 'token-limits'])
    expect([...LIB_SECURITY_SECTION_IDS]).toEqual(['ssrf', 'token-limits'])
  })

  it('hides the deferred telegram section from operations registry and nav metadata', () => {
    expect(OPERATIONS_SECTION_IDS).not.toContain('telegram')
    expect(LIB_OPERATIONS_SECTION_IDS).not.toContain('telegram')
    expect([...OPERATIONS_SECTION_IDS]).toEqual([...LIB_OPERATIONS_SECTION_IDS])
  })
})
