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
  confirmedBrandPatch,
  syncPublicBrand,
} from '@/features/reseller/shared/brand-cache'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import { parseSiteBrand } from '@/lib/site-types'

import { siteAdminKeys, type adjustSite, type getSite } from '../api'
import type { AdminSite, AdminSiteBrand } from '../types'

type SiteUpdate = Awaited<ReturnType<typeof adjustSite>>
type SiteChanges = Parameters<typeof adjustSite>[1] | 'settlement'

/** Never apply another card's snapshot, even if the follow-up GET fails. */
function confirmedSiteFields(
  updated: SiteUpdate,
  changes: SiteChanges
): Partial<AdminSite> {
  if (changes === 'settlement') {
    return {
      settle_holds: updated.settle_holds,
      settle_hold_reason: updated.settle_hold_reason,
    }
  }
  const fields: Partial<AdminSite> = {}
  if ('cost_factor' in changes || changes.clear?.includes('cost_factor')) {
    fields.cost_factor = updated.cost_factor
    // Until the fresh GET, let the UI use the new override or the cached tier.
    fields.effective_cost_factor = undefined
  }
  if (
    'allowed_groups' in changes ||
    changes.clear?.includes('allowed_groups')
  ) {
    fields.allowed_groups = updated.allowed_groups
  }
  if ('home_page_content' in changes) {
    fields.home_page_content = updated.home_page_content
  }
  if ('contact_info' in changes) fields.contact_info = updated.contact_info
  if ('seo_index' in changes) fields.seo_index = updated.seo_index
  if ('visibility' in changes) fields.visibility = updated.visibility
  return fields
}

function patchBrandJSON(raw: string, patch: AdminSiteBrand): string {
  // Legacy brand JSON can contain additional fields outside the editor schema.
  let original: unknown
  try {
    original = JSON.parse(raw)
  } catch {
    return JSON.stringify(patch)
  }
  return JSON.stringify({
    ...(original && typeof original === 'object' && !Array.isArray(original)
      ? original
      : {}),
    ...patch,
  })
}

export async function mergeSiteUpdate(
  client: QueryClient,
  updated: SiteUpdate,
  changes: SiteChanges
) {
  const queryKey = siteAdminKeys.site(updated.id)
  const fields = confirmedSiteFields(updated, changes)
  const brand = changes === 'settlement' ? undefined : changes.brand
  const saved = parseSiteBrand(updated.brand)
  const patch = brand && confirmedBrandPatch(brand, saved)
  await Promise.all([
    client.cancelQueries({ queryKey }),
    brand && syncPublicBrand(client, updated.id, brand, saved),
  ])
  setAuthQueryData<Awaited<ReturnType<typeof getSite>>>(
    client,
    queryKey,
    (cached) => {
      if (!cached || cached.site.id !== updated.id) return undefined
      const site = { ...cached.site, ...fields }
      if (patch) site.brand = patchBrandJSON(site.brand, patch)
      return { ...cached, site }
    }
  )
  void client.invalidateQueries({ queryKey: siteAdminKeys.all })
  return { ...fields, brand: patch }
}
