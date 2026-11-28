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
/**
 * Lightweight section IDs, defaults, and navigation metadata for all 8
 * `/system-settings/*` groups. Keeping these pure constants in `lib/` breaks
 * the 31-file reverse coupling between `components/layout` / route guards and
 * `features/system-settings/*`, and keeps settings registries out of the
 * initial synchronous bundle.
 */
import type { TFunction } from 'i18next'

export interface SystemSettingsSectionMeta<TId extends string = string> {
  readonly id: TId
  readonly titleKey: string
}

export const SITE_SECTIONS_META = [
  { id: 'system-info', titleKey: 'System Information' },
  { id: 'notice', titleKey: 'System Notice' },
  { id: 'header-navigation', titleKey: 'Header navigation' },
  { id: 'sidebar-modules', titleKey: 'Sidebar modules' },
  { id: 'adty-site', titleKey: 'ADTY AI Site' },
  { id: 'adty-seo', titleKey: 'Home Page SEO' },
] as const
export const SITE_SECTION_IDS = SITE_SECTIONS_META.map((s) => s.id)
export const SITE_DEFAULT_SECTION = 'system-info' as const

export const AUTH_SECTIONS_META = [
  { id: 'basic-auth', titleKey: 'Basic Authentication' },
  { id: 'bot-protection', titleKey: 'Bot Protection' },
] as const
export const AUTH_SECTION_IDS = AUTH_SECTIONS_META.map((s) => s.id)
export const AUTH_DEFAULT_SECTION = 'basic-auth' as const

export const BILLING_SECTIONS_META = [
  { id: 'quota', titleKey: 'Quota Settings' },
  { id: 'currency', titleKey: 'Currency & Display' },
  { id: 'model-pricing', titleKey: 'Model Pricing' },
  { id: 'group-pricing', titleKey: 'Group Pricing' },
  { id: 'payment', titleKey: 'Payment Gateway' },
] as const
export const BILLING_SECTION_IDS = BILLING_SECTIONS_META.map((s) => s.id)
export const BILLING_DEFAULT_SECTION = 'quota' as const

export const MODELS_SECTIONS_META = [
  { id: 'global', titleKey: 'Global Model Configuration' },
  { id: 'gemini', titleKey: 'Gemini' },
  { id: 'claude', titleKey: 'Claude' },
  { id: 'grok', titleKey: 'Grok' },
] as const
export const MODELS_SECTION_IDS = MODELS_SECTIONS_META.map((s) => s.id)
export const MODELS_DEFAULT_SECTION = 'global' as const

export const POLICY_SECTIONS_META = [
  { id: 'filtering', titleKey: 'Request checks' },
  { id: 'routing', titleKey: 'Sessions and retries' },
  { id: 'health', titleKey: 'Channel health' },
] as const
export const POLICY_SECTION_IDS = POLICY_SECTIONS_META.map((s) => s.id)
export const POLICY_DEFAULT_SECTION = 'routing' as const

export const SECURITY_SECTIONS_META = [
  { id: 'rate-limit', titleKey: 'Rate Limiting' },
  { id: 'user-limits', titleKey: 'Per-user limits' },
  { id: 'ssrf', titleKey: 'SSRF Protection' },
  { id: 'token-limits', titleKey: 'Token Limits' },
] as const
export const SECURITY_SECTION_IDS = SECURITY_SECTIONS_META.map((s) => s.id)
export const SECURITY_DEFAULT_SECTION = 'rate-limit' as const

export const CONTENT_SECTIONS_META = [
  { id: 'dashboard', titleKey: 'Data Dashboard' },
  { id: 'announcements', titleKey: 'Announcements' },
  { id: 'uptime-kuma', titleKey: 'Channel Status Monitor' },
  { id: 'adty-legal', titleKey: 'Multilingual Legal Pages' },
] as const
export const CONTENT_SECTION_IDS = CONTENT_SECTIONS_META.map((s) => s.id)
export const CONTENT_DEFAULT_SECTION = 'announcements' as const

export const OPERATIONS_SECTIONS_META = [
  { id: 'email', titleKey: 'Email & Notifications' },
  { id: 'data-retention', titleKey: 'Data retention' },
  { id: 'logs', titleKey: 'Log Maintenance' },
  { id: 'performance', titleKey: 'Performance' },
  { id: 'telegram', titleKey: 'Telegram bots' },
  { id: 'notice-templates', titleKey: 'Fixed notice templates' },
  { id: 'translation', titleKey: 'System translation' },
] as const
export const OPERATIONS_SECTION_IDS = OPERATIONS_SECTIONS_META.map((s) => s.id)
export const OPERATIONS_DEFAULT_SECTION = 'email' as const

export function buildSystemSettingsNavItems<TId extends string>(
  basePath: string,
  sections: readonly SystemSettingsSectionMeta<TId>[],
  t: TFunction,
  badges?: Partial<Record<TId, string>>
) {
  return sections.map((section) => {
    const badge = badges?.[section.id]
    return {
      title: t(section.titleKey),
      url: `${basePath}/${section.id}`,
      ...(badge ? { badge } : {}),
    }
  })
}
