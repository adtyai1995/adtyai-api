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
import { useMutation } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'

import { useAuthQuery } from '@/hooks/use-auth-query'
import { handleServerError } from '@/lib/handle-server-error'
import { useAdtyUiStore } from '@/stores/adty-ui-store'

import { adtyTopupQueryKeys, cancelAdtyOrder, getAdtyOrder } from './api'
import { getServerNowSeconds, useNowSeconds } from './lib/countdown'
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

type CancelPaymentOrderOptions = {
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
  isResuming: boolean
  isCreating: boolean
  isCanceling: boolean
  isQueryError: boolean
  queryError: unknown
  refetchOrder: () => Promise<unknown>
  cancelOrder: (options?: CancelPaymentOrderOptions) => Promise<boolean>
}

function isOrderExpiredAt(
  order: AdtyOrder | undefined,
  nowSeconds: number
): boolean {
  if (!order || order.confirming) return false
  if (order.status === 'expired') return true
  const expireAt = order.ext?.expire_at ?? 0
  return order.status === 'pending' && expireAt > 0 && nowSeconds >= expireAt
}

/**
 * Shared payment order state machine for Epay and USDT dialogs:
 * UI store dialog flag sync, creation on mount, 3s polling while active pending,
 * visibility-change refetch, countdown/expiry tracking, settled cleanup, and
 * re-entry-safe order cancellation.
 */
export function usePaymentOrderLifecycle(
  options: UsePaymentOrderLifecycleOptions
): PaymentOrderLifecycle {
  const initialTradeNo = options.tradeNo
  const isResuming = Boolean(initialTradeNo)
  const { onSettled, refetchOnVisible = true } = options
  const [tradeNo, setTradeNo] = useState<string | undefined>(initialTradeNo)
  const setPaymentDialogOpen = useAdtyUiStore(
    (state) => state.setPaymentDialogOpen
  )
  const mountedRef = useRef(true)
  const settledRef = useRef(false)
  const createStartedRef = useRef(false)
  const cancelingRef = useRef(false)
  const expiredRecheckedTradeNoRef = useRef<string | null>(null)
  const optionsRef = useRef(options)

  useEffect(() => {
    optionsRef.current = options
  }, [options])

  useEffect(() => {
    mountedRef.current = true
    setPaymentDialogOpen(true)
    return () => {
      mountedRef.current = false
      setPaymentDialogOpen(false)
    }
  }, [setPaymentDialogOpen])

  const createMutation = useMutation({
    mutationFn: () => optionsRef.current.createOrder(),
    onSuccess: (createdOrder) => {
      if (!mountedRef.current) return
      setTradeNo(createdOrder.trade_no)
    },
    onError: (error) => {
      if (!mountedRef.current) return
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

  const orderQuery = useAuthQuery({
    queryKey: adtyTopupQueryKeys.order(tradeNo ?? ''),
    queryFn: () => getAdtyOrder(tradeNo ?? ''),
    enabled: Boolean(tradeNo),
    refetchInterval: (query) => {
      const data = query.state.data
      if (data?.status !== 'pending') return false
      if (isOrderExpiredAt(data, getServerNowSeconds())) return false
      return ORDER_POLL_INTERVAL_MS
    },
  })

  const order: AdtyOrder | undefined =
    orderQuery.data?.trade_no === tradeNo
      ? orderQuery.data
      : createMutation.data
  const status = order?.status
  const ext = order?.ext
  const expireAt =
    ext?.expire_at && ext.expire_at > 0 ? ext.expire_at : undefined
  const now = useNowSeconds(status === 'pending', expireAt)
  const expired = isOrderExpiredAt(order, now)
  const isActivePending = status === 'pending' && !expired && !order?.confirming

  const { refetch } = orderQuery
  // Once local countdown hits expire_at while server still reported pending,
  // re-query the server once to confirm whether payment actually succeeded.
  useEffect(() => {
    if (
      tradeNo &&
      status === 'pending' &&
      expired &&
      expiredRecheckedTradeNoRef.current !== tradeNo
    ) {
      expiredRecheckedTradeNoRef.current = tradeNo
      void refetch()
    }
  }, [tradeNo, status, expired, refetch])

  // Always force a server re-check on returning to the tab while the server
  // has not yet reported a terminal status, even if the local countdown
  // reached 0 while the user was paying in an external app.
  useEffect(() => {
    if (!refetchOnVisible) return
    const onVisible = () => {
      if (
        document.visibilityState === 'visible' &&
        tradeNo &&
        (!status || status === 'pending')
      ) {
        void refetch()
      }
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [refetch, refetchOnVisible, tradeNo, status])

  useEffect(() => {
    if (status && status !== 'pending' && !settledRef.current) {
      settledRef.current = true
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
    isResuming,
    isCreating: createMutation.isPending,
    isCanceling,
    isQueryError: orderQuery.isError,
    queryError: orderQuery.error,
    refetchOrder: refetch,
    cancelOrder,
  }
}
