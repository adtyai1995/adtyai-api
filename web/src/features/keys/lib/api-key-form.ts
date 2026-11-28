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
import type { TFunction } from 'i18next'
import { z } from 'zod'

import { parseQuotaFromDollars, quotaUnitsToDollars } from '@/lib/format'

import type { ApiKey, ApiKeyFormData } from '../types'

// ============================================================================
// Form Schema
// ============================================================================

export function getApiKeyFormSchema(t: TFunction) {
  return z
    .object({
      name: z.string().min(1, t('Please enter a name')),
      remain_quota_dollars: z.number().optional(),
      expired_time: z.date().nullable(),
      unlimited_quota: z.boolean(),
      model_limits: z.array(z.string()),
      allow_ips: z.string().optional(),
      rate_limit_per_minute: z.number().int().min(0).optional(),
      rate_limit_tpm: z.number().int().min(0).optional(),
      rate_limit_concurrency: z.number().int().min(0).optional(),
      allow_user_quota_query: z.boolean(),
      group: z
        .string()
        .trim()
        .min(1, t('Please select a group'))
        .refine((value) => value !== 'auto', {
          message: t('Please select a group'),
        }),
      tokenCount: z.number().int().min(1).max(20).optional(),
    })
    .superRefine((data, ctx) => {
      if (data.unlimited_quota) {
        return
      }

      if (
        data.remain_quota_dollars === undefined ||
        data.remain_quota_dollars < 0
      ) {
        ctx.addIssue({
          code: 'custom',
          path: ['remain_quota_dollars'],
          message: t('Quota must be zero or greater'),
        })
      }
    })
}

export type ApiKeyFormValues = z.infer<ReturnType<typeof getApiKeyFormSchema>>

// ============================================================================
// Form Defaults
// ============================================================================

export const API_KEY_FORM_DEFAULT_VALUES: ApiKeyFormValues = {
  name: '',
  remain_quota_dollars: 10,
  expired_time: null,
  unlimited_quota: true,
  model_limits: [],
  allow_ips: '',
  rate_limit_per_minute: 0,
  rate_limit_tpm: 0,
  rate_limit_concurrency: 0,
  allow_user_quota_query: true,
  group: '',
  tokenCount: 1,
}

export function getApiKeyFormDefaultValues(
  defaultGroup = ''
): ApiKeyFormValues {
  return {
    ...API_KEY_FORM_DEFAULT_VALUES,
    group: defaultGroup === 'auto' ? '' : defaultGroup.trim(),
  }
}

// ============================================================================
// Form Data Transformation
// ============================================================================

/**
 * Transform form data to API payload
 */
export function transformFormDataToPayload(
  data: ApiKeyFormValues,
  original?: { remain_quota: number; unlimited_quota: boolean }
): ApiKeyFormData {
  const remainQuota = data.unlimited_quota
    ? 0
    : parseQuotaFromDollars(data.remain_quota_dollars || 0)
  const quotaUnchanged =
    original !== undefined &&
    original.unlimited_quota === data.unlimited_quota &&
    (data.unlimited_quota || remainQuota === original.remain_quota)
  return {
    name: data.name,
    remain_quota: quotaUnchanged ? undefined : remainQuota,
    expired_time: data.expired_time
      ? Math.floor(data.expired_time.getTime() / 1000)
      : -1,
    unlimited_quota: data.unlimited_quota,
    model_limits_enabled: data.model_limits.length > 0,
    model_limits: data.model_limits.join(','),
    allow_ips: data.allow_ips || '',
    rate_limit_per_minute: data.rate_limit_per_minute || 0,
    rate_limit_tpm: data.rate_limit_tpm || 0,
    rate_limit_concurrency: data.rate_limit_concurrency || 0,
    allow_user_quota_query: data.allow_user_quota_query,
    group: data.group.trim(),
    auto_groups: [],
    cross_group_retry: false,
  }
}

/**
 * Transform API key data to form defaults
 */
export function transformApiKeyToFormDefaults(
  apiKey: ApiKey,
  fallbackGroup = ''
): ApiKeyFormValues {
  const trimmedGroup = apiKey.group?.trim() ?? ''
  const trimmedFallback = fallbackGroup === 'auto' ? '' : fallbackGroup.trim()
  const group =
    trimmedGroup && trimmedGroup !== 'auto' ? trimmedGroup : trimmedFallback

  return {
    name: apiKey.name,
    remain_quota_dollars: apiKey.unlimited_quota
      ? 0
      : quotaUnitsToDollars(apiKey.remain_quota),
    expired_time:
      apiKey.expired_time > 0 ? new Date(apiKey.expired_time * 1000) : null,
    unlimited_quota: apiKey.unlimited_quota,
    model_limits: apiKey.model_limits
      ? apiKey.model_limits.split(',').filter(Boolean)
      : [],
    allow_ips: apiKey.allow_ips || '',
    rate_limit_per_minute: apiKey.rate_limit_per_minute || 0,
    rate_limit_tpm: apiKey.rate_limit_tpm || 0,
    rate_limit_concurrency: apiKey.rate_limit_concurrency || 0,
    allow_user_quota_query: !!apiKey.allow_user_quota_query,
    group,
    tokenCount: 1,
  }
}
