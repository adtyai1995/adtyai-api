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
import { chatDraft } from '@/components/settings/live-chat'
import type { ChatSettings } from '@/lib/site-types'

export const ADTY_CHAT_OPTION = 'adty_site_setting.chat'

/** Saved values of adty_site_setting (setting/adty_setting/site.go). */
export type AdtySiteDefaults = ChatSettings & {
  chatVersion: string
  api_base_url: string
  support_email: string
  telegram_url: string
  support_hours: string
  wallet_notice: string
  voucher_purchase_url: string
}

/**
 * Option defaults for the site settings page (adty task 8.3). getOptionValue
 * only reads back keys that have a default, so without these the form is
 * always empty.
 */
export const ADTY_SITE_OPTION_DEFAULTS = {
  SiteChatVersion: '',
  'adty_site_setting.api_base_url': '',
  'adty_site_setting.support_email': '',
  'adty_site_setting.telegram_url': '',
  'adty_site_setting.support_hours': '',
  'adty_site_setting.chat_provider': '',
  'adty_site_setting.salesmartly_project': '',
  'adty_site_setting.tawk_property_id': '6b0d72a2425b743d02ff24f0',
  'adty_site_setting.tawk_widget_id': '1k8m8firu',
  'adty_site_setting.wallet_notice': '',
  'adty_site_setting.voucher_purchase_url': '',
}

export type AdtySiteOptionSettings = typeof ADTY_SITE_OPTION_DEFAULTS

export function toAdtySiteDefaults(
  settings: AdtySiteOptionSettings
): AdtySiteDefaults {
  return {
    chatVersion: settings.SiteChatVersion,
    api_base_url: settings['adty_site_setting.api_base_url'],
    support_email: settings['adty_site_setting.support_email'],
    telegram_url: settings['adty_site_setting.telegram_url'],
    support_hours: settings['adty_site_setting.support_hours'],
    ...chatDraft({
      chat_provider: settings['adty_site_setting.chat_provider'],
      salesmartly_project: settings['adty_site_setting.salesmartly_project'],
      tawk_property_id: settings['adty_site_setting.tawk_property_id'],
      tawk_widget_id: settings['adty_site_setting.tawk_widget_id'],
    }),
    wallet_notice: settings['adty_site_setting.wallet_notice'],
    voucher_purchase_url: settings['adty_site_setting.voucher_purchase_url'],
  }
}
