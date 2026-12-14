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

import type {
  OwnerCustomer,
  OwnerPage,
  OwnerSiteStatus,
  OwnerTopUp,
  SiteDomain,
  SiteDomainRole,
} from '@/lib/site-types'

export type { OwnerCustomer, OwnerPage, OwnerTopUp, SiteDomain, SiteDomainRole }

/** Customer risk flags shown in site owner customer lists. */
export type OwnerCustomerRiskFlag = 'self_use' | 'migration'

/** One enabled site tier entry in GET /api/adty/site/tier-progress. */
export type OwnerSiteTierItem = {
  code: string
  name: string
  min_principal_usd: string
  deposit_usd: string
  cost_factor: string
  partner_referral_rate: string
  is_default: boolean
  is_current: boolean
  principal_met: boolean
  deposit_met: boolean
  qualified: boolean
}

/** Next upgrade target tier in GET /api/adty/site/tier-progress. */
type OwnerSiteNextTier = {
  code: string
  name: string
  cost_factor: string
  min_principal_usd: string
  deposit_usd: string
  principal_remaining_usd: string
  deposit_remaining_usd: string
}

/** GET /api/adty/site/tier-progress (service.AdtyOwnerSiteTierProgress). */
export type OwnerSiteTierProgress = {
  tier_code: string
  tier_name: string
  tier_mode: 'auto' | 'manual' | string
  cost_factor: string
  deposit_required_usd: string
  partner_referral_rate: string
  effective_referrer_rate?: string
  effective_referrer_rate_source?: 'site_override' | 'tier' | 'global_default'
  effective_principal_usd: string
  margin_balance_usd: string
  tiers: OwnerSiteTierItem[]
  next_tier: OwnerSiteNextTier | null
}

/** Brand fields the owner may edit; rendered as plain text everywhere. */
export type SiteBrand = {
  name: string
  logo_url: string
  title?: string
  favicon_url?: string
  notice: string
  support_contact: string
  tawk_property_id?: string
  tawk_widget_id?: string
  wallet_notice?: string
  voucher_purchase_url?: string
  docs_url?: string
}

/** One site price row (model.AdtySitePrice). Decimals are strings. */
export type SitePrice = {
  id: number
  site_id: number
  user_id: number
  group: string
  model?: string
  markup: string
  pending_markup: string
  pending_at: number
  version: number
}

/** One payment method the owner may put a gift on (service.AdtySiteBonusMethod). */
type OwnerBonusMethod = {
  method: string
  enabled: boolean
  /** Decimal fraction, not a percent and not an amount tier: 0.025 pays 2.5%. */
  rate: string
}

/** Per-site multilingual legal documents (en, zh-CN). */
export type SiteLegalDocs = {
  user_agreement: Record<string, string>
  privacy_policy: Record<string, string>
}

export type SiteMailSaveProvider = 'smtp' | 'resend'
type SiteMailProvider = '' | SiteMailSaveProvider

/** GET /api/adty/site/mail-config — secrets are never returned in plaintext. */
export type SiteMailConfig = {
  provider: SiteMailProvider
  sender_name: string
  smtp_server: string
  smtp_port: number
  smtp_account: string
  smtp_from: string
  smtp_sender_name: string
  smtp_token_configured: boolean
  smtp_ssl_enabled: boolean
  smtp_starttls_enabled: boolean
  smtp_insecure_skip_verify: boolean
  smtp_force_auth_login: boolean
  resend_from: string
  resend_sender_name: string
  resend_api_key_configured: boolean
  updated_at?: number
}

export type SiteMailConfigUpdate = {
  provider: SiteMailSaveProvider
  sender_name?: string
  smtp_server?: string
  smtp_port?: number
  smtp_account?: string
  smtp_from?: string
  smtp_sender_name?: string
  smtp_token?: string
  clear_smtp_token?: boolean
  smtp_ssl_enabled?: boolean
  smtp_starttls_enabled?: boolean
  smtp_insecure_skip_verify?: boolean
  smtp_force_auth_login?: boolean
  resend_from?: string
  resend_sender_name?: string
  resend_api_key?: string
  clear_resend_api_key?: boolean
}

/** Per-subsite basic authentication settings (GET/PUT /api/adty/site/auth-config). */
export type SiteAuthConfig = {
  password_login_enabled: boolean
  register_enabled: boolean
  password_register_enabled: boolean
  email_verification_enabled: boolean
  email_domain_restriction_enabled: boolean
  email_alias_restriction_enabled: boolean
  email_domain_whitelist: string[]
}

export type SiteAuthConfigView = SiteAuthConfig & {
  mail_configured: boolean
  auth_config_revision: number
}

export type SiteAuthConfigUpdate = Partial<
  Omit<SiteAuthConfig, 'password_login_enabled'>
> & {
  expected_revision: number
}

type OwnerPricingGroup = {
  id: string
  names: Record<string, string>
  base_ratio: string
}

/** GET /api/adty/site/self (controller/adty_site_owner.go). */
export type OwnerSite = {
  id: number
  status: OwnerSiteStatus
  subdomain: string
  root_domain: string
  host: string
  base_url: string
  public_base_url?: string
  api_base_url?: string
  cost_factor: string
  custom_domain_enabled: boolean
  domain_automation_enabled?: boolean
  cname_target?: string
  domain_mainland_target?: string
  edge_mainland_enabled?: boolean
  edge_acme_alias_suffix?: string
  sender_domain_enabled: boolean
  brand: SiteBrand
  home_page_content?: string
  legal_docs?: SiteLegalDocs
  /** Payment methods Root authorized for this site's gift, with the owner's rule. */
  bonus_methods: OwnerBonusMethod[]
  auth_config?: SiteAuthConfig
  mail_configured?: boolean
  seo_index: boolean
  close_execute_at: number
  close_requested_at?: number
  prices: SitePrice[] | null
  /** Only these groups are editable. Missing data is distinct from an empty list. */
  pricing_groups?: OwnerPricingGroup[] | null
  pricing_version: number
  domains: SiteDomain[] | null
  visibility: Record<string, string>
}

/** One day (or the total) of GET /api/adty/site/stats. Money fields are USD decimal strings. */
type SiteDayStats = {
  day: string
  new_customers: number
  paid_customers: number
  active_customers: number
  topup_usd?: string
  revenue_usd: string
  platform_usd: string
  earning_usd: string
  bonus_usd: string
  refund_usd: string
  skipped_usd: string
}

type SiteHourEstimate = {
  revenue_usd: string
  platform_usd: string
  earning_usd: string
}

export type SiteStats = {
  from: string
  to: string
  total: SiteDayStats
  series: SiteDayStats[] | null
  pending_hour?: SiteHourEstimate
  pending_hour_partner_usd?: string
}

export type EarningKind =
  | 'usage'
  | 'refund'
  | 'bonus'
  | 'bonus_reversal'
  | 'trial'
  | 'skipped'

type EarningRow = {
  id: number
  day: string
  user_id: number
  kind: EarningKind
  reason?: 'self_use' | 'migration'
  revenue_usd: string
  earning_usd: string
  status: 'pending' | 'available' | 'void'
  settled_at: number
}

type SiteBalances = {
  requires_review?: boolean
  pending_usd: string
  pending_hour_usd?: string
  maturing_usd: string
  next_unlock_at: number
  skipped_usd: string
  available_usd: string
  operating_available_usd: string
  frozen_usd: string
  withdrawn_usd: string
}

export type OwnerEarnings = {
  balances: SiteBalances
  page: OwnerPage<EarningRow>
}

type OwnerToken = {
  id: number
  name: string
  status: number
  accessed_time: number
  created_time: number
}

export type OwnerCustomerDetail = {
  customer: OwnerCustomer
  tokens?: OwnerToken[]
  /** This customer's own prices (user_id = customer). */
  prices: SitePrice[] | null
  pricing_version: number
}

export type OwnerLog = {
  id: number
  created_at: number
  type: number
  model_name: string
  token_name: string
  quota: number
  prompt_tokens: number
  completion_tokens: number
  use_time: number
  is_stream: boolean
}

/** Result of PUT /api/adty/site/pricing. */
export type PricingResult = {
  version: number
  immediate: string[] | null
  /** Group ('' is the default) → time the increase takes effect. */
  pending: Record<string, number> | null
}

export type OwnerPartnerOverview = {
  partner_code: string
  share_url: string
  share_url_configured: boolean
  site_status: string
  link_active: boolean
  default_rate_percent: number
  freeze_days: number
  referred_count: number
  pending_lead_count: number
  total_earned_usd: string
  frozen_usd: string
  pending_hour_usd: string
}

export type OwnerPartnerSiteItem = {
  id: number
  masked_name: string
  status: string
  rate_percent: string
  opened_at: number
  stopped_at: number
  pending_hour_usd: string
  frozen_usd: string
  total_earned_usd: string
}

type OwnerPartnerEarningStatus =
  | 'pending'
  | 'settled'
  | 'available'
  | 'void'
  | string

export type OwnerPartnerEarningItem = {
  id: number
  hour_slot: string
  referrer_site_id: number
  referred_site_id: number
  masked_name: string
  rate_percent: string
  gross_commission_usd: string
  offset_applied_usd: string
  credited_usd: string
  status: OwnerPartnerEarningStatus
  available_at: number
  settled_at: number
  created_at?: number
}
