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

import { ROLE } from '@/lib/roles'
import type { AuthUser } from '@/stores/auth-store'

import { canSaveModelMetadata } from '../lib/model-permissions'

function makeAdmin(perms: {
  create?: boolean
  write?: boolean
  delete?: boolean
}): AuthUser {
  return {
    id: 15,
    username: 'model-admin',
    role: ROLE.ADMIN,
    permissions: {
      admin_permissions: { adty_model: { read: true, ...perms } },
    },
  }
}

describe('R25-02 canSaveModelMetadata create visibility permission', () => {
  it('blocks creating a hidden model without adty_model:delete', () => {
    const createOnly = makeAdmin({ create: true })
    expect(
      canSaveModelMetadata(createOnly, null, {
        model_name: 'new-model',
        name_rule: 0,
        status: 1,
      })
    ).toBe(true)
    expect(
      canSaveModelMetadata(createOnly, null, {
        model_name: 'new-model',
        name_rule: 0,
        status: 0,
      })
    ).toBe(false)
  })

  it('allows creating a hidden model when admin holds both create and delete', () => {
    const createAndDelete = makeAdmin({ create: true, delete: true })
    expect(
      canSaveModelMetadata(createAndDelete, null, {
        model_name: 'new-model',
        name_rule: 0,
        status: 0,
      })
    ).toBe(true)
  })
})
