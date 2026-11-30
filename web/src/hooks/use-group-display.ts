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
import { useCallback, useMemo } from 'react'
import { useTranslation } from 'react-i18next'

import { pickContentText, toContentLang } from '@/lib/adty-lang'
import type { GroupDisplayItem } from '@/lib/group-display-types'
import { useGroupDisplayStore } from '@/stores/adty-group-display-store'

export type GroupDisplay = {
  /** Display name in the current language, with an English fallback. */
  name: (id: string) => string
  /** Description: current language → English → ''. */
  desc: (id: string) => string
  /** Compare IDs by the creation order supplied by the group catalog. */
  compare: (a: string, b: string) => number
  groups: GroupDisplayItem[]
}

/** Reads localized names and creation order loaded by GroupDisplaySync. */
export function useGroupDisplay(): GroupDisplay {
  const { i18n } = useTranslation()
  const lang = toContentLang(i18n.resolvedLanguage || i18n.language)
  const groups = useGroupDisplayStore((state) => state.groups)
  const byId = useMemo(() => {
    const map = new Map<string, GroupDisplayItem>()
    for (const group of groups) map.set(group.id, group)
    return map
  }, [groups])

  const name = useCallback(
    (id: string) => pickContentText(byId.get(id)?.names, lang) || '—',
    [byId, lang]
  )
  const desc = useCallback(
    (id: string) => pickContentText(byId.get(id)?.descs, lang),
    [byId, lang]
  )
  const compare = useMemo(() => {
    const position = new Map(groups.map((group, index) => [group.id, index]))
    return (a: string, b: string) =>
      (position.get(a) ?? groups.length) - (position.get(b) ?? groups.length)
  }, [groups])
  // One stable object per language and group list, so callers can list it in
  // effect dependencies without re-running on every render.
  return useMemo(
    () => ({ name, desc, compare, groups }),
    [name, desc, compare, groups]
  )
}
