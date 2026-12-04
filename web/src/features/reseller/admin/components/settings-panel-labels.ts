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
import type { ResellerSettingsUpdate } from '../types'

export function resellerFieldLabel(
  key: string,
  t: (k: string) => string
): string {
  switch (key) {
    case 'enabled':
      return t('Reseller sites')
    case 'root_domains':
      return t('Root domains')
    case 'reserved_subdomains':
      return t('Reserved subdomains')
    case 'unknown_host_mode':
      return t('Unknown host handling')
    case 'markup_increase_delay_hours':
      return t('Supply price increase delay (hours, 0 = immediate)')
    case 'close_notice_days':
      return t('Close notice days (at least 7)')
    case 'fingerprint_window_days':
      return t('Fingerprint window (days)')
    case 'customer_lookup_per_hour':
      return t('Customer lookups per hour')
    case 'max_custom_domains_per_site':
      return t('Custom domains per site')
    case 'custom_domain_creates_per_hour':
      return t('Custom domains added per hour')
    case 'site_login_only':
      return t('Site customers sign in only on their site')
    case 'custom_domain_enabled':
      return t('Custom domains')
    case 'self_use_check_enabled':
      return t('Check for self-use')
    case 'migration_check_enabled':
      return t('Check for main site migration')
    case 'visibility':
      return t('What site owners can see by default')
    case 'domain_automation_enabled':
      return t('Domain automation')
    case 'aliyun_domain':
      return t('Aliyun root domain')
    case 'domain_mainland_target':
      return t('Mainland target')
    case 'aliyun_access_key_id':
      return t('Aliyun AccessKey ID')
    case 'aliyun_access_key_Secret':
      return t('Aliyun AccessKey Secret')
    case 'cloudflare_apiToken':
      return t('Cloudflare API token')
    case 'cloudflare_zone_id':
      return t('Cloudflare zone ID')
    case 'cloudflare_account_id':
      return t('Cloudflare account ID')
    case 'cname_target':
      return t('CNAME target')
    case 'fallback_origin':
      return t('Fallback origin')
    case 'edge_mainland_enabled':
      return t('Enable mainland China acceleration')
    case 'edge_acme_alias_suffix':
      return t('ACME verification alias suffix')
    case 'edge_acme_email':
      return t('ACME registration email')
    case 'edge_acme_staging':
      return t('ACME staging environment')
    case 'edge_node_ip':
      return t('Edge node IPv4 address')
    case 'edge_node_ips':
      return t('Edge node IPv4 addresses')
    case 'edge_failover_to_cf':
      return t('Edge failover to Cloudflare')
    case 'edge_probe_enabled':
      return t('Enable origin HTTPS health probe')
    case 'edge_auto_failover':
      return t('Automatic node failover')
    case 'edge_main_site_enabled':
      return t('Accelerate main site website domain')
    case 'edge_main_site_host':
      return t('Main site edge hostname')
    case 'edge_main_site_origin_sni':
      return t('Main site origin SNI (optional)')
    case 'partner_contact_telegram':
      return t('Official partner Telegram')
    case 'partner_referral_default_rate':
      return t('Default partner referral rate (%)')
    case 'partner_referral_freeze_days':
      return t('Partner referral freeze period (days)')
    case 'turnstile_widgets':
      return t('Turnstile widgets')
    case 'turnstile_widget_secret':
      return t('Turnstile widget secrets')
    default:
      return key
  }
}

export function resellerWarningText(
  warning: string,
  t: (k: string) => string
): string {
  switch (warning) {
    case 'cleared_secret:cloudflare_api_token':
      return t(
        'Cloudflare API token could not be decrypted and was cleared; please re-enter it.'
      )
    case 'cleared_secret:turnstile_widget_secrets':
      return t(
        'Turnstile widget secrets could not be decrypted and was cleared; please re-enter them.'
      )
    case 'cleared_secret:aliyun_access_key_id':
      return t(
        'Aliyun AccessKey ID could not be decrypted and was cleared; please re-enter it.'
      )
    case 'cleared_secret:aliyun_access_key_secret':
      return t(
        'Aliyun AccessKey Secret could not be decrypted and was cleared; please re-enter it.'
      )
    case 'cleared_secret:credential':
      return t(
        'A saved credential could not be decrypted and was cleared; please re-enter it.'
      )
    case 'Custom domains are on but Turnstile is not configured (account id or widgets missing): new domains will not be registered for human verification.':
      return t(
        'Custom domains are on but Turnstile is not configured (account id or widgets missing): new domains will not be registered for human verification.'
      )
    default:
      if (warning.startsWith('cleared_secret:')) {
        return t(
          'A saved credential could not be decrypted and was cleared; please re-enter it.'
        )
      }
      return t(warning)
  }
}

export function stripSecretSettingsFields(
  body: ResellerSettingsUpdate
): ResellerSettingsUpdate {
  const permitted = { ...body }
  delete permitted.cloudflare_apiToken
  delete permitted.aliyun_access_key_id
  delete permitted.aliyun_access_key_Secret
  delete permitted.domain_automation_enabled
  delete permitted.aliyun_domain
  delete permitted.domain_mainland_target
  delete permitted.cloudflare_zone_id
  delete permitted.cloudflare_account_id
  delete permitted.cname_target
  delete permitted.fallback_origin
  delete permitted.edge_mainland_enabled
  delete permitted.edge_acme_alias_suffix
  delete permitted.edge_acme_staging
  delete permitted.edge_node_ip
  delete permitted.edge_node_ips
  delete permitted.edge_failover_to_cf
  delete permitted.edge_probe_enabled
  delete permitted.edge_auto_failover
  delete permitted.edge_main_site_enabled
  delete permitted.edge_main_site_host
  delete permitted.edge_main_site_origin_sni
  delete permitted.partner_contact_telegram
  delete permitted.partner_referral_default_rate
  delete permitted.partner_referral_freeze_days
  delete permitted.turnstile_widgets
  delete permitted.turnstile_widget_secret
  delete permitted.clear_secrets
  return permitted
}
