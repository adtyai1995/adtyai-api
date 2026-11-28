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
import { useMutation, useQuery } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'

import { handleServerError } from '@/lib/handle-server-error'
import { useAdtyUiStore } from '@/stores/adty-ui-store'

import { adtyTopupQueryKeys, cancelAdtyOrder, getAdtyOrder } from './api'
import { useNowSeconds } from './lib/countdown'
import { clearPendingPayment, savePendingPayment } from './lib/pending-payment'
import type { AdtyOrder, AdtyOrderExt, AdtyOrderStatus } from './types'

const ORDER_POLL_INTERVAL_MS = 3000

export type UsePaymentOrderLifecycleOptions = {
  /** Existing order number to resume; when omitted, `createOrder` runs on mount. */
  tradeNo?: string
  /** Creates a new order when no `tradeNo` is supplied. */
  createOrder: () => Promise<AdtyOrder>
  /** Called when the dialog should close (creation error or default cancel). */
  onClose: () => void
  /** Called once when the order transitions out of `pending`. */
  onSettled: () => Promise<void> | void
  /** Refetch the order immediately when the page becomes visible again. Defaults to `true`. */
  refetchOnVisible?: boolean
}

export type CancelPaymentOrderOptions = {
  onSuccess?: () => void
  onError?: (error: unknown) => void
}

export type PaymentOrderLifecycle = {
  tradeNo: string | undefined
  order: AdtyOrder | undefined
  ext: AdtyOrderExt | null | undefined
  status: AdtyOrderStatus | undefined
  now: number
  expired: boolean
  isActivePending: boolean
  isCreating: boolean
  isCanceling: boolean
  isQueryError: boolean
  queryError: unknown
  refetchOrder: () => Promise<unknown>
  cancelOrder: (options?: CancelPaymentOrderOptions) => Promise<boolean>
}

/**
 * Shared payment order state machine for Epay and USDT dialogs:
 * UI store dialog flag sync, creation on mount, 3s polling while pending,
 * visibility-change refetch, countdown/expiry tracking, settled cleanup, and
 * re-entry-safe order cancellation.
 */
export function usePaymentOrderLifecycle(
  options: UsePaymentOrderLifecycleOptions
): PaymentOrderLifecycle {
  const initialTradeNo = options.tradeNo
  const { onSettled, refetchOnVisible = true } = options
  const [tradeNo, setTradeNo] = useState<string | undefined>(initialTradeNo)
  const setPaymentDialogOpen = useAdtyUiStore(
    (state) => state.setPaymentDialogOpen
  )
  const settledRef = useRef(false)
  const createStartedRef = useRef(false)
  const cancelingRef = useRef(false)
  const optionsRef = useRef(options)

  useEffect(() => {
    optionsRef.current = options
  }, [options])

  useEffect(() => {
    setPaymentDialogOpen(true)
    return () => setPaymentDialogOpen(false)
  }, [setPaymentDialogOpen])

  const createMutation = useMutation({
    mutationFn: () => optionsRef.current.createOrder(),
    onSuccess: (createdOrder) => {
      setTradeNo(createdOrder.trade_no)
      if (createdOrder.ext) {
        savePendingPayment(window.localStorage, {
          tradeNo: createdOrder.trade_no,
          method: createdOrder.payment_method,
          expireAt: createdOrder.ext.expire_at,
        })
      }
    },
    onError: (error) => {
      handleServerError(error)
      optionsRef.current.onClose()
    },
  })

  const { mutate: createOrder } = createMutation
  useEffect(() => {
    if (!initialTradeNo && !createStartedRef.current) {
      createStartedRef.current = true
      createOrder()
    }
  }, [initialTradeNo, createOrder])

  const orderQuery = useQuery({
    queryKey: adtyTopupQueryKeys.order(tradeNo ?? ''),
    queryFn: () => getAdtyOrder(tradeNo ?? ''),
    enabled: Boolean(tradeNo),
    refetchInterval: (query) =>
      query.state.data?.status === 'pending' ? ORDER_POLL_INTERVAL_MS : false,
  })

  const order: AdtyOrder | undefined =
    orderQuery.data?.trade_no === tradeNo
      ? orderQuery.data
      : createMutation.data
  const status = order?.status
  const ext = order?.ext
  const now = useNowSeconds(status === 'pending')
  const expired =
    status === 'expired' ||
    Boolean(ext && ext.expire_at > 0 && now >= ext.expire_at && status === 'pending')
  const isActivePending = status === 'pending' && !expired

  const { refetch } = orderQuery
  useEffect(() => {
    if (!refetchOnVisible) return
    const onVisible = () => {
      if (document.visibilityState === 'visible' && tradeNo) {
        void refetch()
      }
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [refetch, refetchOnVisible, tradeNo])

  useEffect(() => {
    if (status && status !== 'pending' && !settledRef.current) {
      settledRef.current = true
      clearPendingPayment(window.localStorage)
      void onSettled()
    }
  }, [status, onSettled])

  const cancelMutation = useMutation({
    mutationFn: (no: string) => cancelAdtyOrder(no),
  })
  const { mutateAsync: cancelOrderAsync, isPending: isCanceling } =
    cancelMutation

  const cancelOrder = useCallback(
    async (cancelOptions?: CancelPaymentOrderOptions): Promise<boolean> => {
      if (cancelingRef.current || isCanceling) return false
      cancelingRef.current = true
      try {
        if (tradeNo) {
          await cancelOrderAsync(tradeNo)
        }
        clearPendingPayment(window.localStorage)
        if (cancelOptions?.onSuccess) {
          cancelOptions.onSuccess()
        } else {
          optionsRef.current.onClose()
        }
        return true
      } catch (error) {
        if (cancelOptions?.onError) {
          cancelOptions.onError(error)
        } else {
          handleServerError(error)
        }
        return false
      } finally {
        cancelingRef.current = false
      }
    },
    [cancelOrderAsync, isCanceling, tradeNo]
  )

  return {
    tradeNo,
    order,
    ext,
    status,
    now,
    expired,
    isActivePending,
    isCreating: createMutation.isPending,
    isCanceling,
    isQueryError: orderQuery.isError,
    queryError: orderQuery.error,
    refetchOrder: refetch,
    cancelOrder,
  }
}
