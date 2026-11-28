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
import { useQuery } from '@tanstack/react-query'

import { isHttpUrl } from '@/lib/content-format'
import { requireServerSuccess } from '@/lib/server-error-message'

import { getHomePageContent } from '../api'
import type { HomePageContentResult } from '../types'

const HOME_PAGE_CONTENT_QUERY_KEY = ['home-page-content'] as const

/**
 * Hook to load and manage custom home page content
 * Supports both Markdown/HTML content and iframe URLs
 */
export function useHomePageContent(): HomePageContentResult {
  const { data, isPending } = useQuery({
    queryKey: HOME_PAGE_CONTENT_QUERY_KEY,
    queryFn: async () => {
      const response = requireServerSuccess(await getHomePageContent())
      return response.data ?? ''
    },
    staleTime: 60_000,
  })

  const content = data ?? ''
  const isUrl = isHttpUrl(content)

  return { content, isLoaded: !isPending, isUrl }
}
