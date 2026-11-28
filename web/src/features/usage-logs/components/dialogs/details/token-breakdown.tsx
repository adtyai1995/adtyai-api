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
import { useTranslation } from 'react-i18next'

import { Label } from '@/components/ui/label'
import { BILLING_PRICING_VARS } from '@/features/pricing/lib/billing-expr'
import { toIntlLocale } from '@/i18n/languages'
import { formatNumber } from '@/lib/format'

import type { UsageLog } from '../../../data/schema'
import type { LogOtherData } from '../../../types'
import { DetailRow, DetailSection } from '../log-detail-layout'

export function TokenBreakdown(props: { log: UsageLog; other: LogOtherData }) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const { log, other } = props

  const promptTokens = log.prompt_tokens || 0
  const completionTokens = log.completion_tokens || 0
  const cacheRead = other.cache_tokens || 0
  const cacheWrite = other.cache_creation_tokens || 0
  const cacheWrite5m = other.cache_creation_tokens_5m || 0
  const cacheWrite1h = other.cache_creation_tokens_1h || 0
  const cacheWrite12h = other.cache_creation_tokens_12h || 0
  // cache_creation_tokens counts OpenAI 30-minute and 12-hour writes together.
  const cacheWrite30m =
    cacheWrite12h > 0 ? Math.max(cacheWrite - cacheWrite12h, 0) : 0
  const hasTokens = promptTokens > 0 || completionTokens > 0

  if (!hasTokens) return null

  const rows: Array<{ label: string; value: string }> = [
    {
      label: t('Input Tokens'),
      value: formatNumber(promptTokens, locale),
    },
    {
      label: t('Output Tokens'),
      value: formatNumber(completionTokens, locale),
    },
  ]

  if (cacheRead > 0) {
    rows.push({
      label: t('Cache Read'),
      value: formatNumber(cacheRead, locale),
    })
  }

  if (other.image_cache_tokens !== undefined) {
    rows.push({
      label: t('Image Cache'),
      value: formatNumber(other.image_cache_tokens, locale),
    })
  }

  if (
    cacheWrite > 0 &&
    cacheWrite5m === 0 &&
    cacheWrite1h === 0 &&
    cacheWrite12h === 0
  ) {
    rows.push({
      label: t('Cache Write'),
      value: formatNumber(cacheWrite, locale),
    })
  }

  if (cacheWrite5m > 0) {
    rows.push({
      label: t('Cache Write (5m)'),
      value: formatNumber(cacheWrite5m, locale),
    })
  }

  if (cacheWrite1h > 0) {
    rows.push({
      label: t('Cache Write (1h)'),
      value: formatNumber(cacheWrite1h, locale),
    })
  }

  if (cacheWrite30m > 0) {
    rows.push({
      label: t('Cache Write (30m)'),
      value: formatNumber(cacheWrite30m, locale),
    })
  }

  if (cacheWrite12h > 0) {
    rows.push({
      label: t('Cache Write (12h)'),
      value: formatNumber(cacheWrite12h, locale),
    })
  }

  if (other.image && other.image_output) {
    rows.push({
      label: t('Image Tokens'),
      value: formatNumber(other.image_output, locale),
    })
  }

  return (
    <DetailSection label={t('Token Breakdown')}>
      {rows.map((row) => (
        <DetailRow key={row.label} label={row.label} value={row.value} mono />
      ))}
      {other.billing_tokens && (
        <div
          role='group'
          aria-label={t('Billable token breakdown')}
          className='space-y-2'
        >
          <Label className='text-xs font-semibold'>
            {t('Billable token breakdown')}
          </Label>
          {BILLING_PRICING_VARS.map((variable) => {
            const count = other.billing_tokens?.[variable.key]
            if (count === undefined || !Number.isFinite(count)) return null
            return (
              <DetailRow
                key={variable.key}
                label={t(variable.shortLabel)}
                value={formatNumber(count, locale)}
                mono
              />
            )
          })}
        </div>
      )}
    </DetailSection>
  )
}
