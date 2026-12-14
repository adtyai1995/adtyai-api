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
import { useState } from 'react'

import { createIdempotencyKey } from '@/lib/idempotency'
import { useAuthStore } from '@/stores/auth-store'

import type { SiteDebtRepaymentRequest } from '../api'

type DebtIntent = { key: string; digest: string }

/** Only an opaque number and request digest persist; receipts stay in memory. */
export function useClosedSiteDebtIntent(siteId: number) {
  const userId = useAuthStore((s) => s.auth.user?.id)
  const slot = `adty-site-debt:${userId}:${siteId}`
  const read = (): DebtIntent | null => {
    let raw
    try {
      raw = localStorage.getItem(slot)
    } catch {
      throw new Error(
        'Cannot recover the previous repayment request. Keep browser data and contact support.'
      )
    }
    if (raw === null) return null
    const value: unknown = JSON.parse(raw)
    if (
      !value ||
      typeof value !== 'object' ||
      !('key' in value) ||
      !('digest' in value) ||
      typeof value.key !== 'string' ||
      !value.key ||
      value.key.length > 64 ||
      typeof value.digest !== 'string' ||
      !/^[a-f0-9]{64}$/.test(value.digest)
    ) {
      throw new Error(
        'Cannot recover the previous repayment request. Keep browser data and contact support.'
      )
    }
    return { key: value.key, digest: value.digest }
  }
  const [saved, setSaved] = useState<DebtIntent | null>(() => {
    try {
      return read()
    } catch {
      return null
    }
  })
  const clear = (key: string) => {
    if (read()?.key === key) localStorage.removeItem(slot)
    setSaved(null)
  }
  const prepare = async (
    body: Omit<SiteDebtRepaymentRequest, 'idempotency_key'>
  ) => {
    if (!userId || useAuthStore.getState().auth.user?.id !== userId) {
      throw new Error('No permission to perform this action')
    }
    const bytes = await crypto.subtle.digest(
      'SHA-256',
      new TextEncoder().encode(JSON.stringify({ site_id: siteId, ...body }))
    )
    const digest = Array.from(new Uint8Array(bytes), (byte) =>
      byte.toString(16).padStart(2, '0')
    ).join('')
    const reserve = () => {
      const previous = read()
      if (previous) {
        setSaved(previous)
        if (previous.digest !== digest) {
          throw new Error(
            'Re-enter the original repayment details to recover the previous request.'
          )
        }
        return previous.key
      }
      const intent = { key: createIdempotencyKey('site-debt'), digest }
      try {
        localStorage.setItem(slot, JSON.stringify(intent))
      } catch {
        throw new Error(
          'This repayment was not sent. Allow browser storage and retry.'
        )
      }
      if (read()?.key !== intent.key) throw new Error('Check previous request')
      setSaved(intent)
      return intent.key
    }
    return navigator.locks ? navigator.locks.request(slot, reserve) : reserve()
  }
  return { saved, prepare, clear }
}
