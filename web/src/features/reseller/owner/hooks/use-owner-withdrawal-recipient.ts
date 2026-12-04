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
import { useState } from 'react'

import {
  canonicalWithdrawNetworks,
  type UsdtNetwork,
} from '@/lib/withdrawal-shared'

/** A recipient belongs to its selected chain, even when another chain accepts the same address format. */
export function useOwnerWithdrawalRecipient(enabledNetworks?: string[]) {
  const networks = canonicalWithdrawNetworks(enabledNetworks)
  const [network, setNetwork] = useState<UsdtNetwork | ''>()
  const [accountNo, setAccountNo] = useState('')

  function selectNetwork(next: UsdtNetwork | '') {
    setNetwork(next)
    setAccountNo('')
  }
  if (enabledNetworks && network === undefined) {
    setNetwork(networks[0] ?? '')
  } else if (enabledNetworks && network && !networks.includes(network)) {
    selectNetwork('')
  }

  return {
    networks,
    network: network ?? '',
    selectNetwork,
    accountNo,
    setAccountNo,
  }
}
