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
import { createFileRoute, redirect } from '@tanstack/react-router'

import { PublicLayout } from '@/components/layout/components/public-layout'
import { AdtyLanding } from '@/features/adty-home'
import { prepareRootHome } from '@/features/adty-seo/home-language'
import { useRemovePrerenderOnMount } from '@/features/adty-seo/prerender-cleanup'
import { useAuthStore } from '@/stores/auth-store'

function HomePage() {
  useRemovePrerenderOnMount()
  return (
    <PublicLayout showMainContainer={false}>
      <AdtyLanding />
    </PublicLayout>
  )
}

export const Route = createFileRoute('/')({
  // ADTY task 9.3: `/` is English; a remembered home language or a signed-in
  // user's non-English interface goes to that language's home URL.
  beforeLoad: async ({ location }) => {
    const signedIn = Boolean(useAuthStore.getState().auth.user)
    const target = await prepareRootHome(signedIn)
    if (target) {
      // Internal redirects need a route target so intent preloading can follow
      // the language URL instead of repeatedly preloading `/`.
      throw redirect({ to: target, search: location.search, replace: true })
    }
  },
  component: HomePage,
})
