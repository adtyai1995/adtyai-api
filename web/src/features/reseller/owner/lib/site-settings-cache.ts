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
import { toast } from 'sonner'

import {
  confirmedBrandPatch,
  syncPublicBrand,
} from '@/features/reseller/shared/brand-cache'
import { setAuthQueryData } from '@/hooks/use-auth-query'

import { saveOwnerSite, siteOwnerKeys, type OwnerSiteSave } from '../api'
import type { OwnerSite } from '../types'

/** Only acknowledge fields from this card, even when the PUT returns a full snapshot. */
export async function saveOwnerSettings(
  client: QueryClient,
  changes: Parameters<typeof saveOwnerSite>[0],
  t: (key: string) => string
): Promise<OwnerSiteSave> {
  const updated = await saveOwnerSite(changes)
  await Promise.all([
    client.cancelQueries({ queryKey: siteOwnerKeys.site }),
    changes.brand &&
      syncPublicBrand(client, updated.id, changes.brand, updated.brand),
  ])
  const merged = setAuthQueryData<OwnerSite>(
    client,
    siteOwnerKeys.site,
    (site) => {
      if (!site || site.id !== updated.id) return undefined
      const next = { ...site }
      if (changes.brand) {
        next.brand = {
          ...site.brand,
          ...confirmedBrandPatch(changes.brand, updated.brand),
        }
      }
      if ('home_page_content' in changes) {
        next.home_page_content = updated.home_page_content
      }
      if ('legal_docs' in changes) next.legal_docs = updated.legal_docs
      if ('seo_index' in changes) next.seo_index = updated.seo_index
      return next
    }
  )
  void client.invalidateQueries({ queryKey: siteOwnerKeys.all })
  if ('refresh_required' in updated && updated.refresh_required) {
    toast.warning(t('Settings saved, but site details could not be refreshed.'))
  } else if (
    changes.brand ||
    'legal_docs' in changes ||
    'home_page_content' in changes
  ) {
    toast.success(t('Saved successfully'))
  }
  return merged ?? updated
}
