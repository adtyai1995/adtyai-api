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
import {
  useInfiniteQuery,
  useQuery,
  type DefaultError,
  type InfiniteData,
  type QueryClient,
  type QueryKey,
  type Updater,
  type UseInfiniteQueryOptions,
  type UseInfiniteQueryResult,
  type UseQueryOptions,
  type UseQueryResult,
} from '@tanstack/react-query'

import { useAuthStore } from '@/stores/auth-store'

/** Returns the active authenticated user ID (or undefined when anonymous). */
export function useAuthUserId(): number | undefined {
  return useAuthStore((state) => state.auth.user?.id)
}

/**
 * Appends the active user scope to a query key while keeping the leading
 * key prefix untouched so `invalidateQueries({ queryKey: prefix })` keeps
 * working without changes.
 */
export function withAuthUserScope<TKey extends QueryKey>(
  queryKey: TKey,
  userId: number | undefined
): readonly [...TKey, { readonly authUserId: number | null }] {
  return [...queryKey, { authUserId: userId ?? null }] as const
}

/** Writes to the active user's scoped cache entry created by `useAuthQuery`. */
export function setAuthQueryData<TData>(
  queryClient: QueryClient,
  queryKey: QueryKey,
  updater: Updater<TData | undefined, TData | undefined>
): TData | undefined {
  const userId = useAuthStore.getState().auth.user?.id
  return queryClient.setQueryData<TData>(
    withAuthUserScope(queryKey, userId),
    updater
  )
}

/**
 * Drop-in replacement for `useQuery` on authenticated endpoints that scopes
 * every cache entry to the active user ID so account switches never reuse
 * stale data from another account.
 */
export function useAuthQuery<
  TQueryFnData = unknown,
  TError = DefaultError,
  TData = TQueryFnData,
  TQueryKey extends QueryKey = QueryKey,
>(
  options: UseQueryOptions<TQueryFnData, TError, TData, TQueryKey>
): UseQueryResult<TData, TError> {
  const userId = useAuthUserId()
  const scopedKey = withAuthUserScope(
    options.queryKey,
    userId
  ) as unknown as TQueryKey
  return useQuery<TQueryFnData, TError, TData, TQueryKey>({
    ...options,
    queryKey: scopedKey,
  })
}

/** User-scoped drop-in replacement for `useInfiniteQuery`. */
export function useAuthInfiniteQuery<
  TQueryFnData,
  TError = DefaultError,
  TData = InfiniteData<TQueryFnData>,
  TQueryKey extends QueryKey = QueryKey,
  TPageParam = unknown,
>(
  options: UseInfiniteQueryOptions<
    TQueryFnData,
    TError,
    TData,
    TQueryKey,
    TPageParam
  >
): UseInfiniteQueryResult<TData, TError> {
  const userId = useAuthUserId()
  const scopedKey = withAuthUserScope(
    options.queryKey,
    userId
  ) as unknown as TQueryKey
  return useInfiniteQuery<TQueryFnData, TError, TData, TQueryKey, TPageParam>({
    ...options,
    queryKey: scopedKey,
  })
}
