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
import type { QueryClient } from '@tanstack/react-query'

import {
  chatSnapshot,
  normalizeChatForSave,
} from '@/components/settings/live-chat'
import { adtySiteQueryKey, type AdtySite } from '@/lib/adty-site'
import { isTawkId, resolveChatProvider } from '@/lib/chat/config'
import { CHAT_FIELDS, type AdminSiteBrand } from '@/lib/site-types'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

/** A brand response includes fields the submitting card did not write. */
export function confirmedBrandPatch(
  changes: AdminSiteBrand,
  saved: AdminSiteBrand
): AdminSiteBrand {
  const patch: AdminSiteBrand = {}
  for (const key of Object.keys(changes) as (keyof AdminSiteBrand)[]) {
    patch[key] = saved[key] ?? ''
  }
  return patch
}

/** Project a confirmed support change into the current host's public GET. */
export async function syncPublicBrand(
  client: QueryClient,
  siteId: number,
  changes: AdminSiteBrand,
  saved: AdminSiteBrand
) {
  const chatChanged = CHAT_FIELDS.some((key) => key in changes)
  const contactChanged = 'support_contact' in changes
  const query = { queryKey: adtySiteQueryKey, exact: true }
  if (chatChanged || contactChanged) {
    await client.cancelQueries(query)
    client.setQueryData<AdtySite | null>(adtySiteQueryKey, (site) => {
      if (!site?.site_id || site.site_id !== siteId) return undefined
      const next = { ...site }
      if (chatChanged) {
        // The editor retains inactive IDs. Public clients must only see a
        // complete, valid pair for an active (including legacy) Tawk site.
        const chat = normalizeChatForSave(chatSnapshot(saved))
        if (
          resolveChatProvider(chat) !== 'tawk' ||
          !isTawkId(chat.tawk_property_id) ||
          !isTawkId(chat.tawk_widget_id)
        ) {
          chat.tawk_property_id = ''
          chat.tawk_widget_id = ''
        }
        Object.assign(next, chat)
      }
      if (contactChanged) {
        const contact = saved.support_contact?.trim() ?? ''
        if (contact) next.support_contact = contact
        else delete next.support_contact
        next.support_email = /^[^\s@<>]+@[^\s@<>]+$/.test(contact)
          ? contact
          : ''
      }
      return next
    })
  }
  void client.invalidateQueries(query)
  void client.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
}
