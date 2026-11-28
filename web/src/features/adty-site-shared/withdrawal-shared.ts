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
import type { StatusVariant } from '@/components/status-badge'
import { api } from '@/lib/api'
import { requireServerSuccess } from '@/lib/server-error-message'

// Same patterns as service/referral_withdraw.go: TRON base58 for TRC20,
// 0x + 40 hex characters for BEP20, Polygon and X Layer.
export const USDT_NETWORKS = ['TRC20', 'BEP20', 'POLYGON', 'XLAYER'] as const
export type UsdtNetwork = (typeof USDT_NETWORKS)[number]

const USDT_ADDRESS_PATTERNS: Record<UsdtNetwork, RegExp> = {
  TRC20: /^T[1-9A-HJ-NP-Za-km-z]{33}$/,
  BEP20: /^0x[0-9a-fA-F]{40}$/,
  POLYGON: /^0x[0-9a-fA-F]{40}$/,
  XLAYER: /^0x[0-9a-fA-F]{40}$/,
}

export const ADDRESS_HINTS: Record<UsdtNetwork, string> = {
  TRC20: 'Starts with T, 34 characters',
  BEP20: 'Starts with 0x, 42 characters',
  POLYGON: 'Starts with 0x, 42 characters',
  XLAYER: 'Starts with 0x, 42 characters',
}

export function usdtNetworkLabel(network: string): string {
  if (network === 'XLAYER') return 'X Layer'
  if (network === 'POLYGON') return 'Polygon'
  return network
}

export function isValidUsdtAddress(
  network: UsdtNetwork,
  address: string
): boolean {
  return USDT_ADDRESS_PATTERNS[network].test(address.trim())
}

/** USDT received after the fixed network fee, never below zero, aligned to 6-decimal USDT precision. */
export function usdtNetAmount(amount: number, fee: number): number {
  return Math.max(0, Math.round((amount - fee) * 1_000_000) / 1_000_000)
}

/**
 * Formats a USDT amount keeping at least 2 and up to 6 fractional digits so
 * 6-decimal USDT values are never truncated by `.toFixed(2)`.
 */
export function formatUsdtAmount(value: number | string): string {
  const num = typeof value === 'number' ? value : Number(String(value).trim())
  if (!Number.isFinite(num)) return String(value)
  const fixed = num.toFixed(6)
  const [whole, frac = ''] = fixed.split('.')
  const trimmedFrac = frac.replace(/0+$/, '')
  const displayFrac = trimmedFrac.length < 2 ? frac.slice(0, 2) : trimmedFrac
  return `${whole}.${displayFrac}`
}

export const CASH_WITHDRAW_METHODS = ['usdt', 'alipay'] as const
export type CashWithdrawMethod = (typeof CASH_WITHDRAW_METHODS)[number]

export function canonicalWithdrawMethods(
  list?: string[]
): CashWithdrawMethod[] {
  if (!Array.isArray(list)) return []
  const set = new Set(list.map((v) => v.trim().toLowerCase()))
  return CASH_WITHDRAW_METHODS.filter((m) => set.has(m))
}

export function canonicalWithdrawNetworks(list?: string[]): UsdtNetwork[] {
  if (!Array.isArray(list)) return []
  const set = new Set(list.map((v) => v.trim().toUpperCase()))
  return USDT_NETWORKS.filter((n) => set.has(n))
}

/** Enabled USDT networks in canonical order (defaults to all 4 when unspecified). */
export function availableUsdtNetworks(networks?: string[]): UsdtNetwork[] {
  if (!Array.isArray(networks)) return [...USDT_NETWORKS]
  return USDT_NETWORKS.filter((item) => networks.includes(item))
}

export type SharedWithdrawalStatus =
  | 'pending'
  | 'approved'
  | 'paid'
  | 'rejected'
  | 'canceled'

export type SharedWithdrawalTarget = 'balance' | 'usdt' | 'alipay' | 'wechat'

export const WITHDRAWAL_STATUS_LABELS: Record<SharedWithdrawalStatus, string> =
  {
    pending: 'Under review',
    approved: 'Approved, awaiting payout',
    paid: 'Paid',
    rejected: 'Rejected',
    canceled: 'Canceled',
  }

export const WITHDRAWAL_STATUS_VARIANTS: Record<
  SharedWithdrawalStatus,
  StatusVariant
> = {
  pending: 'warning',
  approved: 'info',
  paid: 'success',
  rejected: 'danger',
  canceled: 'neutral',
}

export const WITHDRAWAL_TARGET_LABELS: Record<SharedWithdrawalTarget, string> =
  {
    balance: 'Account balance',
    usdt: 'USDT',
    alipay: 'Alipay',
    wechat: 'WeChat Pay',
  }

/** Uploads a QR code (user) or payout proof (admin path); returns a signed link. */
export async function uploadReferralAsset(
  file: File,
  path = '/api/user/referral/upload'
): Promise<string> {
  const form = new FormData()
  form.append('file', file)
  const res = await api.post<{
    success: boolean
    message?: string
    data: { url: string }
  }>(path, form)
  return requireServerSuccess(res.data).data.url
}
