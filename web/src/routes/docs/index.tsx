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

export const Route = createFileRoute('/docs/')({
  component: DocsRedirectPage,
})

function DocsRedirectPage() {
  const docsLink = useDocsLink()
  useEffect(() => {
    const target = docsLink.external ? docsLink.href : '/docs/'
    if (
      typeof window !== 'undefined' &&
      (docsLink.external || window.location.pathname !== '/docs/')
    ) {
      window.location.replace(target)
    }
  }, [docsLink])
  return null
}
