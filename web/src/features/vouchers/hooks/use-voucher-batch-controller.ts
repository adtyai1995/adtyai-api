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
import { useCallback, useRef, useState } from 'react'

import { createIdempotencyKey } from '@/lib/idempotency'

import type { VoucherBatchIssued } from '../api'
import {
  computeVoucherBatchTotal,
  normalizeVoucherBatchResult,
  type NormalizedVoucherBatch,
} from '../export'

export type UseVoucherBatchControllerOptions = {
  /** Optional idempotency key prefix (e.g. 'vch-batch'). */
  intentPrefix?: string
}

export type VoucherBatchResolution =
  | { kind: 'replayed'; reconciled: VoucherBatchIssued; count: number }
  | { kind: 'issued'; batch: NormalizedVoucherBatch }

/**
 * Shared state and idempotent batch-issuance lifecycle used across all 4
 * voucher panels (`VoucherAdminPanel`, `SiteMarginVoucherPanel`,
 * `QuickMarginVoucherDialog`, and subsite owner `VoucherPanel`).
 */
export function useVoucherBatchController(
  options: UseVoucherBatchControllerOptions = {}
) {
  const { intentPrefix } = options
  const [amount, setAmountRaw] = useState('')
  const [countRaw, setCountRawRaw] = useState('1')
  const [reason, setReasonRaw] = useState('')
  const intentRef = useRef<{ signature: string; key: string } | null>(null)
  const [reconciled, setReconciled] = useState<VoucherBatchIssued | null>(null)
  const [batchResult, setBatchResult] = useState<NormalizedVoucherBatch | null>(
    null
  )
  const [resultOpen, setResultOpen] = useState(false)

  const summary = computeVoucherBatchTotal(amount, countRaw)

  const setAmount = useCallback((value: string) => {
    setAmountRaw(value)
    setReconciled(null)
  }, [])

  const setCountRaw = useCallback((value: string) => {
    setCountRawRaw(value)
    setReconciled(null)
  }, [])

  const setReason = useCallback((value: string) => {
    setReasonRaw(value)
    setReconciled(null)
  }, [])

  const clearReconciled = useCallback(() => {
    setReconciled(null)
  }, [])

  const prepareReplacement = useCallback(() => {
    intentRef.current = null
    setReconciled(null)
  }, [])

  const resetForm = useCallback(() => {
    setAmountRaw('')
    setCountRawRaw('1')
    setReasonRaw('')
    setReconciled(null)
    intentRef.current = null
  }, [])

  const resolveIntentKey = useCallback(
    (signature: string): string => {
      if (intentRef.current?.signature !== signature) {
        intentRef.current = {
          signature,
          key: intentPrefix
            ? createIdempotencyKey(intentPrefix)
            : createIdempotencyKey(),
        }
      }
      return intentRef.current.key
    },
    [intentPrefix]
  )

  const handleBatchIssued = useCallback(
    (
      issued: VoucherBatchIssued,
      context: {
        fallbackReason: string
        requestedCount: number
        targetSiteLabel?: string
      }
    ): VoucherBatchResolution => {
      const normalized = normalizeVoucherBatchResult(issued, {
        fallbackReason: context.fallbackReason,
        targetSiteLabel: context.targetSiteLabel,
      })
      if (issued.replayed || !normalized) {
        let resolvedCount = context.requestedCount
        if (issued.count && issued.count > 0) {
          resolvedCount = issued.count
        } else if (Array.isArray(issued.items) && issued.items.length > 0) {
          resolvedCount = issued.items.length
        }
        const reconciledRecord: VoucherBatchIssued = {
          ...issued,
          count: resolvedCount,
        }
        setReconciled(reconciledRecord)
        return {
          kind: 'replayed',
          reconciled: reconciledRecord,
          count: resolvedCount,
        }
      }
      intentRef.current = null
      setReconciled(null)
      setBatchResult(normalized)
      setResultOpen(true)
      setAmountRaw('')
      setCountRawRaw('1')
      setReasonRaw('')
      return { kind: 'issued', batch: normalized }
    },
    []
  )

  const clearIfReconciledId = useCallback(
    (id: number) => {
      if (reconciled?.id === id) {
        intentRef.current = null
        setReconciled(null)
      }
    },
    [reconciled?.id]
  )

  return {
    amount,
    countRaw,
    reason,
    summary,
    reconciled,
    batchResult,
    resultOpen,
    setAmount,
    setCountRaw,
    setReason,
    setResultOpen,
    clearReconciled,
    prepareReplacement,
    resetForm,
    resolveIntentKey,
    handleBatchIssued,
    clearIfReconciledId,
  }
}
