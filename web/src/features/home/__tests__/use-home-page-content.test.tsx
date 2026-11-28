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
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { renderHook, waitFor } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

import * as homeApi from '../api'
import { useHomePageContent } from '../hooks/use-home-page-content'

function createWrapper() {
  const queryClient = new QueryClient({
    defaultOptions: {
      queries: { retry: false },
    },
  })
  return function Wrapper(props: { children: ReactNode }) {
    return (
      <QueryClientProvider client={queryClient}>
        {props.children}
      </QueryClientProvider>
    )
  }
}

describe('useHomePageContent', () => {
  beforeEach(() => {
    window.localStorage.clear()
  })

  afterEach(() => {
    vi.restoreAllMocks()
  })

  it('ignores stale localStorage content when the API request fails', async () => {
    window.localStorage.setItem('home_page_content', '<p>Stale cache</p>')
    vi.spyOn(homeApi, 'getHomePageContent').mockRejectedValue(
      new Error('network down')
    )

    const { result } = renderHook(() => useHomePageContent(), {
      wrapper: createWrapper(),
    })

    expect(result.current.content).toBe('')
    await waitFor(() => {
      expect(result.current.isLoaded).toBe(true)
    })
    expect(result.current.content).toBe('')
  })

  it('loads content from React Query without writing back to localStorage', async () => {
    vi.spyOn(homeApi, 'getHomePageContent').mockResolvedValue({
      success: true,
      data: 'https://example.com/landing',
    })

    const { result } = renderHook(() => useHomePageContent(), {
      wrapper: createWrapper(),
    })

    await waitFor(() => {
      expect(result.current.isLoaded).toBe(true)
    })
    expect(result.current.content).toBe('https://example.com/landing')
    expect(result.current.isUrl).toBe(true)
    expect(window.localStorage.getItem('home_page_content')).toBeNull()
  })
})
