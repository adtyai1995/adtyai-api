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
  ResellerSettings,
  ResellerSettingsUpdate,
  TurnstileWidget,
} from '../types'

/** Rules with a starting value, editable. */
export const RULE_KEYS = [
  'markup_increase_delay_hours',
  'close_notice_days',
  'fingerprint_window_days',
  'customer_lookup_per_hour',
  'max_custom_domains_per_site',
  'custom_domain_creates_per_hour',
] as const
export type RuleKey = (typeof RULE_KEYS)[number]

export const MIN_CLOSE_NOTICE_DAYS = 7

export const RULE_MINIMUMS: Record<RuleKey, number> = {
  markup_increase_delay_hours: 0,
  close_notice_days: MIN_CLOSE_NOTICE_DAYS,
  fingerprint_window_days: 1,
  customer_lookup_per_hour: 0,
  max_custom_domains_per_site: 0,
  custom_domain_creates_per_hour: 0,
}

export function parseResellerRule(key: RuleKey, raw: string): number | null {
  if (raw.trim() === '') return null
  const value = Number(raw)
  return Number.isSafeInteger(value) && value >= RULE_MINIMUMS[key]
    ? value
    : null
}

/** Feature switches other than enabled and the two that need Cloudflare / Resend. */
export const SWITCH_KEYS = [
  'site_login_only',
  'self_use_check_enabled',
  'migration_check_enabled',
] as const
export type SwitchKey = (typeof SWITCH_KEYS)[number]

/** Plain Cloudflare fields (the token is a secret and handled separately). */
const CLOUDFLARE_KEYS = [
  'cloudflare_zone_id',
  'cloudflare_account_id',
  'cname_target',
  'fallback_origin',
  'aliyun_domain',
  'domain_mainland_target',
  'edge_acme_alias_suffix',
  'edge_acme_email',
  'edge_main_site_host',
  'edge_main_site_origin_sni',
] as const
type CloudflareKey = (typeof CLOUDFLARE_KEYS)[number]

/** Visibility keys and allowed values (task 11.7). */
export const VISIBILITY_KEYS = [
  'customer_email',
  'customer_balance',
  'customer_topups',
  'customer_usage',
  'request_logs',
  'customer_tokens',
] as const
export type VisibilityKey = (typeof VISIBILITY_KEYS)[number]

type WidgetDraft = TurnstileWidget & {
  /** Stable React key of the row. */
  key: string
  /** New secret; empty keeps the saved one. */
  secret: string
}

let rowKey = 0
/** A new React key for a widget row. */
export function newRowKey(): string {
  rowKey += 1
  return `row-${rowKey}`
}

export type ResellerDrafts = Record<RuleKey, string> &
  Record<SwitchKey, boolean> &
  Record<CloudflareKey, string> & {
    enabled: boolean
    domain_automation_enabled: boolean
    edge_mainland_enabled: boolean
    edge_acme_staging: boolean
    edge_probe_enabled: boolean
    edge_auto_failover: boolean
    edge_main_site_enabled: boolean
    /** One IPv4 per line (or comma-separated). */
    edge_node_ips: string
    partner_contact_telegram: string
    partner_referral_default_rate: string
    partner_referral_freeze_days: string
    aliyun_id: string
    aliyun_secret: string
    clear_aliyun: boolean
    custom_domain_enabled: boolean
    /** One per line. */
    root_domains: string
    reserved_subdomains: string
    visibility: Record<VisibilityKey, string>
    /** New token; empty keeps the saved one. */
    cloudflare_token: string
    clear_cloudflare_token: boolean
    widgets: WidgetDraft[]
  }

const VISIBILITY_DEFAULTS: Record<VisibilityKey, string> = {
  customer_email: 'masked',
  customer_balance: 'on',
  customer_topups: 'on',
  customer_usage: 'on',
  request_logs: 'on',
  customer_tokens: 'on',
}

function lines(value: string): string[] {
  return value
    .split(/[\n,]/)
    .map((item) => item.trim().toLowerCase())
    .filter(Boolean)
}

function uniqueLines(value: string): string[] {
  const seen = new Set<string>()
  const out: string[] = []
  for (const part of value.split(/[\n,;\s]+/)) {
    const trimmed = part.trim()
    if (!trimmed || seen.has(trimmed)) continue
    seen.add(trimmed)
    out.push(trimmed)
  }
  return out
}

function savedEdgeNodeIPs(saved: ResellerSettings): string[] {
  if (Array.isArray(saved.edge_node_ips) && saved.edge_node_ips.length > 0) {
    return uniqueLines(saved.edge_node_ips.join('\n'))
  }
  if (saved.edge_node_ip?.trim()) {
    return [saved.edge_node_ip.trim()]
  }
  return []
}

export function toResellerDrafts(saved: ResellerSettings): ResellerDrafts {
  const drafts = {
    enabled: saved.enabled,
    domain_automation_enabled: saved.domain_automation_enabled ?? false,
    edge_mainland_enabled: saved.edge_mainland_enabled ?? false,
    edge_acme_staging: saved.edge_acme_staging ?? false,
    edge_probe_enabled: saved.edge_probe_enabled ?? false,
    edge_auto_failover: saved.edge_auto_failover ?? false,
    edge_main_site_enabled: saved.edge_main_site_enabled ?? false,
    edge_node_ips: savedEdgeNodeIPs(saved).join('\n'),
    partner_contact_telegram: saved.partner_contact_telegram ?? '',
    partner_referral_default_rate:
      saved.partner_referral_default_rate == null
        ? ''
        : String(saved.partner_referral_default_rate),
    partner_referral_freeze_days: String(
      saved.partner_referral_freeze_days ?? 7
    ),
    aliyun_id: '',
    aliyun_secret: '',
    clear_aliyun: false,
    custom_domain_enabled: saved.custom_domain_enabled,
    root_domains: (saved.root_domains ?? []).join('\n'),
    reserved_subdomains: (saved.reserved_subdomains ?? []).join('\n'),
    visibility: { ...VISIBILITY_DEFAULTS, ...saved.visibility },
    cloudflare_token: '',
    clear_cloudflare_token: false,
    widgets: (saved.turnstile_widgets ?? []).map((widget) => ({
      ...widget,
      key: newRowKey(),
      secret: '',
    })),
  } as ResellerDrafts
  for (const key of RULE_KEYS) drafts[key] = String(saved[key])
  for (const key of SWITCH_KEYS) drafts[key] = saved[key]
  for (const key of CLOUDFLARE_KEYS) drafts[key] = saved[key] ?? ''
  return drafts
}

/**
 * Whether custom domains can be switched on: the Cloudflare token (saved or
 * typed now), the zone ID and the CNAME target, as the server checks
 * (ResellerSetting.CloudflareConfigured).
 */
export function cloudflareReady(
  saved: ResellerSettings,
  drafts: ResellerDrafts
): boolean {
  const token =
    drafts.cloudflare_token.trim() !== '' ||
    (saved.cloudflare_token_configured && !drafts.clear_cloudflare_token)
  return (
    token &&
    drafts.cloudflare_zone_id.trim() !== '' &&
    drafts.cname_target.trim() !== ''
  )
}

export function edgeMainlandReady(
  saved: ResellerSettings,
  drafts: ResellerDrafts
): boolean {
  return (
    cloudflareReady(saved, drafts) &&
    drafts.domain_mainland_target.trim() !== '' &&
    drafts.edge_acme_alias_suffix.trim() !== ''
  )
}

function sameList(a: string[], b: string[]): boolean {
  return a.length === b.length && a.every((item, index) => item === b[index])
}

/**
 * PUT body with only the changed keys. An emptied money key is sent as null
 * (back to unset); secrets are only sent when a new value was typed, or
 * listed in clear_secrets.
 */
export function buildResellerUpdate(
  saved: ResellerSettings,
  drafts: ResellerDrafts
): ResellerSettingsUpdate {
  const body: ResellerSettingsUpdate = {}
  if (
    drafts.domain_automation_enabled !==
    (saved.domain_automation_enabled ?? false)
  ) {
    body.domain_automation_enabled = drafts.domain_automation_enabled
  }
  if (drafts.edge_mainland_enabled !== (saved.edge_mainland_enabled ?? false)) {
    body.edge_mainland_enabled = drafts.edge_mainland_enabled
  }
  if (drafts.edge_acme_staging !== (saved.edge_acme_staging ?? false)) {
    body.edge_acme_staging = drafts.edge_acme_staging
  }
  if (drafts.edge_probe_enabled !== (saved.edge_probe_enabled ?? false)) {
    body.edge_probe_enabled = drafts.edge_probe_enabled
  }
  if (drafts.edge_auto_failover !== (saved.edge_auto_failover ?? false)) {
    body.edge_auto_failover = drafts.edge_auto_failover
  }
  if (
    drafts.edge_main_site_enabled !== (saved.edge_main_site_enabled ?? false)
  ) {
    body.edge_main_site_enabled = drafts.edge_main_site_enabled
  }
  const edgeIPs = uniqueLines(drafts.edge_node_ips)
  if (!sameList(edgeIPs, savedEdgeNodeIPs(saved))) {
    body.edge_node_ips = edgeIPs
  }
  const partnerTelegram = drafts.partner_contact_telegram.trim()
  if (partnerTelegram !== (saved.partner_contact_telegram ?? '').trim()) {
    body.partner_contact_telegram = partnerTelegram
  }
  const rawPartnerRate = drafts.partner_referral_default_rate.trim()
  const savedPartnerRate = saved.partner_referral_default_rate ?? null
  if (rawPartnerRate === '') {
    if (savedPartnerRate !== null) {
      body.partner_referral_default_rate = null
    }
  } else {
    const nextPartnerRate = Number(rawPartnerRate)
    if (
      Number.isFinite(nextPartnerRate) &&
      nextPartnerRate !== savedPartnerRate
    ) {
      body.partner_referral_default_rate = nextPartnerRate
    }
  }
  const rawPartnerFreezeDays = drafts.partner_referral_freeze_days.trim()
  const savedPartnerFreezeDays = saved.partner_referral_freeze_days ?? 7
  if (rawPartnerFreezeDays !== '') {
    const nextPartnerFreezeDays = Number(rawPartnerFreezeDays)
    if (
      Number.isInteger(nextPartnerFreezeDays) &&
      nextPartnerFreezeDays !== savedPartnerFreezeDays
    ) {
      body.partner_referral_freeze_days = nextPartnerFreezeDays
    }
  }
  if (drafts.aliyun_id.trim()) {
    body.aliyun_access_key_id = drafts.aliyun_id.trim()
  }
  if (drafts.aliyun_secret.trim()) {
    body.aliyun_access_key_Secret = drafts.aliyun_secret.trim()
  }
  for (const key of RULE_KEYS) {
    const next = parseResellerRule(key, drafts[key])
    if (next !== null && next !== saved[key]) body[key] = next
  }
  for (const key of SWITCH_KEYS) {
    if (drafts[key] !== saved[key]) body[key] = drafts[key]
  }
  for (const key of ['enabled', 'custom_domain_enabled'] as const) {
    if (drafts[key] !== saved[key]) body[key] = drafts[key]
  }

  const roots = lines(drafts.root_domains)
  if (!sameList(roots, saved.root_domains ?? [])) body.root_domains = roots
  const reserved = lines(drafts.reserved_subdomains)
  if (!sameList(reserved, saved.reserved_subdomains ?? [])) {
    body.reserved_subdomains = reserved
  }
  const savedVisibility = {
    ...VISIBILITY_DEFAULTS,
    ...saved.visibility,
  }
  if (
    VISIBILITY_KEYS.some(
      (key) => drafts.visibility[key] !== savedVisibility[key]
    )
  ) {
    body.visibility = { ...drafts.visibility }
  }
  for (const key of CLOUDFLARE_KEYS) {
    const next = drafts[key].trim()
    if (next !== (saved[key] ?? '')) body[key] = next
  }
  const clear: NonNullable<ResellerSettingsUpdate['clear_secrets']> = []
  if (drafts.clear_aliyun) {
    clear.push('aliyun_access_key_id', 'aliyun_access_key_Secret')
  }
  if (drafts.cloudflare_token.trim() !== '') {
    body.cloudflare_apiToken = drafts.cloudflare_token.trim()
  } else if (
    drafts.clear_cloudflare_token &&
    saved.cloudflare_token_configured
  ) {
    clear.push('cloudflare_apiToken')
  }
  const widgets: TurnstileWidget[] = drafts.widgets
    .filter((widget) => widget.id.trim() || widget.site_key.trim())
    .map((widget) => ({
      id: widget.id.trim(),
      site_key: widget.site_key.trim(),
    }))
  if (
    JSON.stringify(widgets) !== JSON.stringify(saved.turnstile_widgets ?? [])
  ) {
    body.turnstile_widgets = widgets
  }
  const secrets: Record<string, string> = {}
  for (const widget of drafts.widgets) {
    if (widget.id.trim() && widget.secret.trim()) {
      secrets[widget.id.trim()] = widget.secret.trim()
    }
  }
  if (Object.keys(secrets).length > 0) body.turnstile_widget_secret = secrets
  if (clear.length > 0) body.clear_secrets = clear
  return body
}

// Refresh untouched inputs while retaining the operator's in-progress values.
// Tier and widget row keys are local React identities generated for each draft.
export function mergeResellerDrafts(
  previous: ResellerSettings,
  draft: ResellerDrafts,
  latest: ResellerSettings
): ResellerDrafts {
  const before = toResellerDrafts(previous)
  const next = toResellerDrafts(latest)
  const valueOf = (value: unknown) =>
    JSON.stringify(value, (key, entry) => (key === 'key' ? undefined : entry))
  const changed = Object.entries(draft).filter(
    ([name, value]) =>
      valueOf(value) !== valueOf(before[name as keyof ResellerDrafts])
  )
  return { ...next, ...Object.fromEntries(changed) }
}
