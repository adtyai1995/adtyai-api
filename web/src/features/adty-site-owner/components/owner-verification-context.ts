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
import { createContext, useContext } from 'react'

import type { SiteOwnerAction } from '@/features/auth/secure-verification'

export type OwnerVerifyContext = {
  /**
   * Asks the owner to verify for one sensitive action on one target and
   * returns the single-use proof token, or null when the owner cancels.
   */
  verify: (
    action: SiteOwnerAction,
    target: number,
    request?: object
  ) => Promise<string | null>
  verifying: boolean
}

export const OwnerVerificationContext =
  createContext<OwnerVerifyContext | null>(null)

export function useOwnerVerification(): OwnerVerifyContext {
  const value = useContext(OwnerVerificationContext)
  if (!value) {
    throw new Error(
      'useOwnerVerification must be used inside OwnerVerificationProvider'
    )
  }
  return value
}
