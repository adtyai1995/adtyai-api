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
import { describe, expect, it, vi } from 'vitest'

import { lazyRouteComponent } from '../route-lazy-component'

describe('lazyRouteComponent', () => {
  it('clears the cached promise after a transient load failure so retry succeeds', async () => {
    const DummyPage = () => null
    const importer = vi
      .fn<() => Promise<{ default: typeof DummyPage }>>()
      .mockRejectedValueOnce(new Error('ChunkLoadError: network flake'))
      .mockResolvedValueOnce({ default: DummyPage })

    const LazyPage = lazyRouteComponent(importer)

    await expect(LazyPage.preload?.()).resolves.toBeUndefined()
    expect(importer).toHaveBeenCalledTimes(1)

    // Subsequent preload retries instead of returning the rejected promise forever.
    await expect(LazyPage.preload?.()).resolves.toBeUndefined()
    expect(importer).toHaveBeenCalledTimes(2)
  })

  it('caches the resolved module across repeated preloads', async () => {
    const DummyPage = () => null
    const importer = vi
      .fn<() => Promise<{ default: typeof DummyPage }>>()
      .mockResolvedValue({ default: DummyPage })

    const LazyPage = lazyRouteComponent(importer)

    await LazyPage.preload?.()
    await LazyPage.preload?.()
    expect(importer).toHaveBeenCalledTimes(1)
  })
})
