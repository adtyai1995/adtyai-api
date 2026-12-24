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
import { afterEach, expect, it, vi } from 'vitest'

import { api } from '@/lib/api'

import { getVendors } from '../api'

afterEach(() => {
  vi.restoreAllMocks()
})

function vendorPage(page: number, total: number) {
  const offset = (page - 1) * 100
  const items = Array.from(
    { length: Math.min(100, total - offset) },
    (_, i) => ({
      id: total - offset - i,
    })
  )
  return {
    data: {
      success: true,
      data: { page, page_size: 100, total, items },
    },
  }
}

it('loads all vendor choices beyond both the server cap and 1,000 rows', async () => {
  const get = vi.spyOn(api, 'get')
  for (let page = 1; page <= 11; page++) {
    get.mockResolvedValueOnce(vendorPage(page, 1001))
  }

  const result = await getVendors()

  expect(result.data?.items.map((vendor) => vendor.id)).toEqual(
    Array.from({ length: 1001 }, (_, i) => 1001 - i)
  )
  expect(get).toHaveBeenCalledTimes(11)
  expect(get).toHaveBeenLastCalledWith('/api/vendors/', {
    params: { p: 11, page_size: 100 },
  })
})

it('returns a later page error instead of incomplete vendor choices', async () => {
  const failure = { success: false, message: 'Failed to load vendors' }
  vi.spyOn(api, 'get')
    .mockResolvedValueOnce(vendorPage(1, 101))
    .mockResolvedValueOnce({ data: failure })

  expect(await getVendors()).toEqual(failure)
})

it('requests just the specified page for a paginated caller', async () => {
  const page = vendorPage(2, 201)
  const get = vi.spyOn(api, 'get').mockResolvedValueOnce(page)
  const params = { p: 2, page_size: 100 }

  expect(await getVendors(params)).toEqual(page.data)
  expect(get).toHaveBeenCalledTimes(1)
  expect(get).toHaveBeenCalledWith('/api/vendors/', { params })
})
