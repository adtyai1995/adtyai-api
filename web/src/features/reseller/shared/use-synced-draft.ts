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
import { useCallback, useState } from 'react'

/**
 * Merges local partial form overrides onto server-derived baseline state,
 * resetting cleanly on save/cancel without stale effect sync bugs.
 */
export function useSyncedDraft<T extends Record<string, unknown>>(baseline: T) {
  const [draft, setDraft] = useState<Partial<T>>({})
  const value: T = { ...baseline, ...draft }
  const patch = useCallback((updates: Partial<T>) => {
    setDraft((prev) => ({ ...prev, ...updates }))
  }, [])
  const reset = useCallback(() => {
    setDraft({})
  }, [])
  return { value, draft, patch, reset }
}
