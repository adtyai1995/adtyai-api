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
import {
  getServerErrorSources,
  getServerErrorStatus,
} from '@/lib/server-error-message'

/**
 * Security-boundary system options that require `option.security.update`
 * step-up verification on the backend (service/security_verification.go).
 */
const SECURITY_BOUNDARY_OPTION_KEYS: ReadonlySet<string> = new Set([
  'UserUsableGroups',
  'EmailProvider',
  'SMTPServer',
  'SMTPPort',
  'SMTPAccount',
  'SMTPToken',
  'SMTPFrom',
  'SMTPSSLEnabled',
  'SMTPStartTLSEnabled',
  'SMTPInsecureSkipVerify',
  'SMTPForceAuthLogin',
  'ResendApiKey',
  'ResendFrom',
  'ServerAddress',
  'TaskPublicAddress',
  'PasswordLoginEnabled',
  'PasswordRegisterEnabled',
  'RegisterEnabled',
  'EmailVerificationEnabled',
  'EmailDomainRestrictionEnabled',
  'EmailDomainWhitelist',
  'EmailAliasRestrictionEnabled',
  'TurnstileCheckEnabled',
  'TurnstileSiteKey',
  'TurnstileSecretKey',
  'CustomCallbackAddress',
  'WorkerUrl',
  'WorkerValidKey',
  'WorkerAllowHttpImageRequestEnabled',
  'TaskPluginEnabled',
  'SelfUseModeEnabled',
  'HomePageContent',
  'tool_price_setting.prices',
  'adty_site_setting.api_base_url',
  'adty_site_setting.site_url',
  'global.pass_through_request_enabled',
  'adty_bepusdt.enabled',
  'adty_bepusdt.base_url',
  'adty_bepusdt.secret',
  'adty_bepusdt.trade_types',
  'GroupRatio',
  'GroupGroupRatio',
  'TopupGroupRatio',
  'adty_group_model_allow',
  'QuotaForNewUser',
  'PreConsumedQuota',
  'Price',
  'USDExchangeRate',
  'MinTopUp',
])

const SECURITY_BOUNDARY_OPTION_PREFIXES = [
  'fetch_setting.',
  'quota_setting.',
  'grok.',
  'adty_epay_setting.',
  'adty_topup_setting.',
  'adty_bepusdt.',
  'adty_site_setting.',
] as const

export function isSecurityBoundaryOptionKey(key: string): boolean {
  const trimmed = key.trim()
  if (
    SECURITY_BOUNDARY_OPTION_PREFIXES.some((prefix) =>
      trimmed.startsWith(prefix)
    )
  ) {
    return true
  }
  return SECURITY_BOUNDARY_OPTION_KEYS.has(trimmed)
}

export function isSecurityProofRequiredError(error: unknown): boolean {
  const status = getServerErrorStatus(error)
  if (status !== undefined && status !== 403) {
    return false
  }
  return getServerErrorSources(error).some(
    (source) => source.code === 'SECURITY_PROOF_REQUIRED'
  )
}

export class SecurityVerificationCancelledError extends Error {
  constructor() {
    super('Security verification cancelled')
    this.name = 'SecurityVerificationCancelledError'
  }
}

export function isSecurityVerificationCancelledError(error: unknown): boolean {
  return error instanceof SecurityVerificationCancelledError
}
