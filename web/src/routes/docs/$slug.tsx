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
import { createFileRoute } from '@tanstack/react-router'
import { useEffect } from 'react'

import { useDocsLink } from '@/hooks/use-docs-link'

export const Route = createFileRoute('/docs/$slug')({
  component: DocSlugRedirectPage,
})

function DocSlugRedirectPage() {
  const { slug } = Route.useParams()
  const cleanSlug = slug.replace(/^\/+/, '')
  const rawPath = cleanSlug ? `/docs/${cleanSlug}` : '/docs/'
  const docsLink = useDocsLink(rawPath)
  useEffect(() => {
    const target = docsLink.href
    if (
      typeof window !== 'undefined' &&
      (docsLink.external || window.location.pathname !== target)
    ) {
      window.location.replace(target)
    }
  }, [docsLink])
  return null
}
