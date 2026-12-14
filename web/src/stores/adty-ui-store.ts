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
import { create } from 'zustand'

type AdtyUiState = {
  /** True while a USDT or Alipay/WeChat payment dialog is open (hides the chat widget). */
  paymentDialogOpen: boolean
  verificationDialogs: number
  beginVerification: () => () => void
  setPaymentDialogOpen: (open: boolean) => void
}

export const useAdtyUiStore = create<AdtyUiState>()((set) => ({
  paymentDialogOpen: false,
  verificationDialogs: 0,
  beginVerification: () => {
    set((state) => ({ verificationDialogs: state.verificationDialogs + 1 }))
    return () =>
      set((state) => ({ verificationDialogs: state.verificationDialogs - 1 }))
  },
  setPaymentDialogOpen: (open) => set({ paymentDialogOpen: open }),
}))

export function isChatPaused(state: AdtyUiState) {
  return state.paymentDialogOpen || state.verificationDialogs > 0
}
