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
import { useEffect } from 'react'

import { Wallet } from '@/features/wallet'
import {
  asOptionalBoolean,
  asOptionalString,
  createSearchValidator,
} from '@/lib/route-search'
import { useAuthStore } from '@/stores/auth-store'

interface WalletSearch {
  show_history?: boolean
  trade_no?: string
}

const validateWalletSearch = createSearchValidator<WalletSearch>((search) => ({
  show_history: asOptionalBoolean(search.show_history),
  trade_no: asOptionalString(search.trade_no),
}))

export const Route = createFileRoute('/_authenticated/wallet/')({
  beforeLoad: () => {
    const user = useAuthStore.getState().auth.user
    if (user?.is_team_employee === true) {
      throw redirect({ to: '/my-team', replace: true })
    }
  },
  component: RouteComponent,
  validateSearch: validateWalletSearch,
})

function RouteComponent() {
  const search = Route.useSearch()
  const navigate = Route.useNavigate()
  const isTeamEmployee = useAuthStore(
    (state) => state.auth.user?.is_team_employee === true
  )

  useEffect(() => {
    if (!isTeamEmployee) return
    void navigate({ to: '/my-team', replace: true })
  }, [isTeamEmployee, navigate])

  if (isTeamEmployee) return null

  return (
    <Wallet
      initialShowHistory={search.show_history}
      returnTradeNo={search.trade_no}
      onReturnClosed={() => {
        void navigate({
          search: (prev) => ({ ...prev, trade_no: undefined }),
          replace: true,
        })
      }}
    />
  )
}
