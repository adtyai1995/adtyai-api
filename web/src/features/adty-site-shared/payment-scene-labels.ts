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

export type AdtyTopupBusiness =
  | 'wallet_topup'
  | 'team_topup'
  | 'owner_self_use_topup'
  | 'owner_margin_topup'

export const ACTIVE_SCENE_BUSINESSES = [
  'wallet_topup',
  'team_topup',
  'owner_margin_topup',
] as const

export type ActiveSceneBusiness = (typeof ACTIVE_SCENE_BUSINESSES)[number]

export const sceneBusinessLabels: Record<string, string> = {
  wallet_topup: 'Site-wide User Top-up',
  team_topup: 'Main-site Team Top-up',
  owner_margin_topup: 'Owner Margin Top-up',
  owner_self_use_topup: 'Owner Self-use Top-up (Legacy)',
}

export const sceneBusinessDescriptions: Record<ActiveSceneBusiness, string> = {
  wallet_topup:
    'Covers main-site users, subsite users, and subsite teams.',
  team_topup: 'Applies to main-site teams only.',
  owner_margin_topup: 'Applies to subsite owner margin deposits.',
}

export const sceneAudienceLabels = {
  all: 'All sites and main site',
  main: 'Main site',
  all_sites: 'All sub-sites',
  selected: 'Selected sites',
} as const

export const sceneUserLabels = {
  main_customer: 'Main-site customers',
  site_customer: 'Site customers',
  site_owner: 'Site owners',
  affiliate: 'Affiliates',
  admin: 'Administrators',
  root: 'Root',
} as const

export const METHOD_LABELS: Record<string, string> = {
  'usdt.trc20': 'USDT · TRC20',
  'usdt.erc20': 'USDT · ERC20',
  'usdt.bep20': 'USDT · BEP20',
  'usdt.polygon': 'USDT · Polygon',
  'usdt.xlayer': 'USDT · X Layer',
  alipay: 'Alipay',
  wxpay: 'WeChat Pay',
}

export const VOUCHER_METHOD_LABELS: Record<string, string> = {
  voucher: 'Voucher redemption',
  main_user: 'Main-site voucher',
  site_customer: 'Site customer voucher',
  site_margin: 'Site margin recharge code',
  site_owner: 'Site owner voucher',
}

export const CHAIN_NAMES: Record<string, string> = {
  'usdt.trc20': 'TRC20',
  'usdt.erc20': 'ERC20',
  'usdt.bep20': 'BEP20',
  'usdt.polygon': 'Polygon',
  'usdt.xlayer': 'X Layer',
}

export function methodLabel(method: string): string {
  const normalized = method.trim().toLowerCase()
  if (normalized in METHOD_LABELS) {
    return METHOD_LABELS[normalized]
  }
  if (normalized in VOUCHER_METHOD_LABELS) {
    return VOUCHER_METHOD_LABELS[normalized]
  }
  if (normalized.startsWith('voucher:')) {
    const sub = normalized.slice('voucher:'.length)
    return VOUCHER_METHOD_LABELS[sub] ?? 'Voucher redemption'
  }
  return METHOD_LABELS[method] ?? method
}

/** Customer-facing method label that avoids leaking main-site/subsite voucher kinds. */
export function customerMethodLabel(method: string): string {
  const normalized = method.trim().toLowerCase()
  if (
    normalized === 'main_user' ||
    normalized === 'site_customer' ||
    normalized === 'voucher:main_user' ||
    normalized === 'voucher:site_customer'
  ) {
    return 'Quota voucher'
  }
  return methodLabel(method)
}
