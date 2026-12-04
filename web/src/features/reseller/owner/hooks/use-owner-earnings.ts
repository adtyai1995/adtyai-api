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
import { useAuthQuery } from '@/hooks/use-auth-query'

import { getOwnerEarnings, siteOwnerKeys } from '../api'

const SPREAD_MATURITY_MS = 24 * 60 * 60 * 1000

export function useOwnerEarnings(siteId?: number, page = 1) {
  return useAuthQuery({
    queryKey: siteOwnerKeys.list('earnings', { siteId, p: page, kind: '' }),
    queryFn: () => getOwnerEarnings(page, '', siteId),
    refetchInterval: (query) => {
      const nextUnlock = query.state.data?.balances.next_unlock_at
      if (!nextUnlock) return false
      const remaining = nextUnlock * 1000 - Date.now()
      // Spread matures within a day. A delay outside that window suggests clock skew.
      return remaining > 0 && remaining <= SPREAD_MATURITY_MS
        ? remaining
        : 30_000
    },
  })
}
