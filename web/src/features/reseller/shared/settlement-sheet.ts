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

import { formatCsvRow } from '@/lib/csv'
import { mentionsRefund } from '@/lib/finance-display'
import { formatTimestamp } from '@/lib/format'
import {
  formatUsd,
  isNegativeAmount,
  isPositiveDecimalUsd,
  isZeroAmount,
} from '@/lib/money-bigint'

import {
  buildSettlementPrintHtmlDocument,
  triggerCsvDownload,
  triggerPrintHtml,
} from './settlement-sheet-print'
import type { SettlementSheet } from './settlement-types'

export { isNegativeAmount, isZeroAmount, triggerCsvDownload, triggerPrintHtml }

export type SettlementLine = {
  id: string
  label: string
  value: string
  raw?: string
  hideWhenZero: boolean
  tone?: 'default' | 'warning'
}

type SettlementSectionId =
  | 'topup-consumption'
  | 'marketing-referral'
  | 'wallet-withdrawals'
  | 'owner-self-use'

export type SettlementSection = {
  id: SettlementSectionId
  title: string
  lines: SettlementLine[]
}

export type SettlementCsvOptions = {
  admin?: boolean
  siteName?: string
  generatedAt?: number
  revisionId?: number
  sources?: string[]
  legacyCoverage?: SettlementSheet['legacy_coverage']
}

export type SettlementPrintHtmlOptions = {
  admin?: boolean
  siteName?: string
  generatedAt?: number
  revisionId?: number
  sources?: string[]
  legacyCoverage?: SettlementSheet['legacy_coverage']
}

/** True when every displayed owner self-use amount is zero. */
export function isOwnerSelfUseAllZero(
  sheet: Pick<
    SettlementSheet,
    | 'owner_self_use_topup_usd'
    | 'owner_self_use_voucher_usd'
    | 'owner_transfer_usd'
    | 'owner_self_use_usd'
    | 'owner_self_use_cost_usd'
  >
): boolean {
  return (
    isZeroAmount(sheet.owner_self_use_topup_usd) &&
    isZeroAmount(sheet.owner_self_use_voucher_usd) &&
    isZeroAmount(sheet.owner_transfer_usd) &&
    isZeroAmount(sheet.owner_self_use_usd) &&
    isZeroAmount(sheet.owner_self_use_cost_usd)
  )
}

/** Filters section rows according to the "Hide zero rows" toggle. */
export function filterVisibleLines(
  lines: SettlementLine[],
  hideZeroRows: boolean
): SettlementLine[] {
  if (!hideZeroRows) return lines
  return lines.filter((line) => !line.hideWhenZero)
}

function parsePaidByCurrency(raw: string | undefined): [string, string][] {
  if (!raw) return []
  try {
    const parsed: unknown = JSON.parse(raw)
    if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
      return []
    }
    return Object.entries(parsed as Record<string, unknown>).map(
      ([currency, amount]) => [currency, String(amount ?? '')]
    )
  } catch {
    return []
  }
}

export function formatSettlementMoney(
  value: string | undefined,
  locale: string | undefined
): string {
  const parsed = Number(value || 0)
  return Number.isFinite(parsed)
    ? formatUsd(parsed, locale)
    : String(value ?? '')
}

export function buildSettlementSections(
  t: TFunction,
  sheet: SettlementSheet,
  locale: string | undefined
): SettlementSection[] {
  const money = (value: string | undefined) =>
    formatSettlementMoney(value, locale)
  const usd = (
    id: string,
    label: string,
    raw: string | undefined
  ): SettlementLine => {
    const normalized = raw ?? '0'
    return {
      id,
      label,
      value: money(normalized),
      raw: normalized,
      hideWhenZero: isZeroAmount(normalized),
    }
  }

  const topupAndConsumption: SettlementLine[] = []
  // A missing key was stripped for this viewer. It is not a recorded zero.
  if (sheet.topup_face_usd != null) {
    topupAndConsumption.push(usd('topup', t('Top-up'), sheet.topup_face_usd))
  }
  if (sheet.paid_usd != null) {
    topupAndConsumption.push(usd('paid', t('Paid in USD'), sheet.paid_usd))
  }
  for (const [currency, amount] of parsePaidByCurrency(
    sheet.paid_by_currency
  )) {
    topupAndConsumption.push({
      id: `paid-${currency || 'other'}`,
      label: t('Other paid amounts'),
      value: `${amount} ${currency}`.trim(),
      hideWhenZero: isZeroAmount(amount),
    })
  }
  topupAndConsumption.push(
    usd('consumption', t('Customer consumption'), sheet.consumption_usd),
    usd('cost', t('Supply cost'), sheet.supply_cost_usd),
    usd('spread', t('Settlement spread'), sheet.spread_usd),
    usd(
      'partner-referral-earning',
      t('Partner referral commission'),
      sheet.partner_referral_earning_usd
    )
  )

  const pendingCoverageLine: SettlementLine = sheet.pending_coverage_unverified
    ? {
        id: 'pending',
        label: t('Pending coverage'),
        value: t('Historical amount requires verification'),
        hideWhenZero: false,
        tone: 'warning',
      }
    : usd('pending', t('Pending coverage'), sheet.pending_coverage_usd)

  const marketingAndReferral: SettlementLine[] = [
    usd('reserve', t('Gift reserve'), sheet.gift_reserve_usd),
    usd('funding', t('Gift funding'), sheet.gift_funding_usd),
    usd('release', t('Gift release'), sheet.gift_release_usd),
    usd('voucher-funding', t('Voucher funding'), sheet.voucher_funding_usd),
    usd('trial', t('Trial expense'), sheet.trial_expense_usd),
    usd('commission', t('Commission'), sheet.commission_usd),
    usd('commission-paid', t('Commission paid'), sheet.commission_paid_usd),
    pendingCoverageLine,
  ]

  const anomalyCount = sheet.anomaly_count ?? 0
  const walletAndWithdrawals: SettlementLine[] = [
    usd('margin', t('Margin change'), sheet.margin_delta_usd),
    usd('margin-topup', t('Margin top-up'), sheet.margin_topup_usd),
    usd(
      'earning-to-margin',
      t('Earnings moved to margin'),
      sheet.earning_to_margin_usd
    ),
    usd('earnings', t('Earnings change'), sheet.earnings_delta_usd),
    usd('available', t('Available change'), sheet.earnings_available_delta_usd),
    usd('frozen', t('Frozen change'), sheet.earnings_frozen_delta_usd),
    usd('withdrawal', t('Withdrawal amount'), sheet.withdrawal_usd),
    usd('fee', t('Withdrawal fee'), sheet.withdrawal_fee_usd),
    usd('adjustment', t('Financial adjustment'), sheet.adjustment_usd),
    {
      id: 'anomalies',
      label: t('Anomalies'),
      value: String(anomalyCount),
      hideWhenZero: anomalyCount === 0,
      tone: anomalyCount > 0 ? 'warning' : 'default',
    },
  ]

  const ownerSelfUse: SettlementLine[] = [
    usd(
      'owner-topup',
      t('Owner self-use top-ups'),
      sheet.owner_self_use_topup_usd ?? '0'
    ),
    usd(
      'owner-voucher',
      t('Owner self-use vouchers'),
      sheet.owner_self_use_voucher_usd ?? '0'
    ),
    usd(
      'owner-transfer',
      t('Transfer to personal balance'),
      sheet.owner_transfer_usd ?? '0'
    ),
    usd('owner-usage', t('Owner API usage'), sheet.owner_self_use_usd ?? '0'),
    usd(
      'owner-cost',
      t('Owner API supply cost'),
      sheet.owner_self_use_cost_usd ?? '0'
    ),
  ]

  return [
    {
      id: 'topup-consumption',
      title: t('Customer top-up & consumption'),
      lines: topupAndConsumption,
    },
    {
      id: 'marketing-referral',
      title: t('Marketing & referral expenses'),
      lines: marketingAndReferral,
    },
    {
      id: 'wallet-withdrawals',
      title: t('Wallet movements & withdrawals'),
      lines: walletAndWithdrawals,
    },
    {
      id: 'owner-self-use',
      title: t('Owner self-use'),
      lines: ownerSelfUse,
    },
  ]
}

export function formatSettlementSources(
  sources: string[] | undefined,
  t: TFunction
): string {
  if (!sources?.length) return t('None')
  return sources
    .map((source) =>
      mentionsRefund(source) ? t('Financial adjustment') : source
    )
    .join(', ')
}

/** Builds a UTF-8 BOM CSV export of the settlement sheet with RFC 4180 + formula-injection safety. */
export function buildSettlementSheetCsv(
  sheet: SettlementSheet,
  t: TFunction,
  locale: string | undefined,
  options?: SettlementCsvOptions
): string {
  const isAdmin = Boolean(options?.admin)
  const sections = buildSettlementSections(t, sheet, locale)
  const generatedAt = options?.generatedAt ?? sheet.generated_at
  const legacyCoverage = options?.legacyCoverage ?? sheet.legacy_coverage ?? []

  const rows: string[] = [
    formatCsvRow([
      { value: t('Category') },
      { value: t('Description') },
      { value: t('Value') },
      { value: t('Amount (USD)') },
    ]),
  ]

  const pushMeta = (label: string, value: string) => {
    rows.push(
      formatCsvRow([
        { value: t('Metadata') },
        { value: label },
        { value },
        { value: '' },
      ])
    )
  }

  pushMeta(t('Date'), sheet.business_day)
  if (options?.siteName) {
    pushMeta(t('Site'), options.siteName)
  } else if (isAdmin) {
    pushMeta(t('Site ID'), String(sheet.site_id))
  }
  pushMeta(t('Timezone'), sheet.timezone)
  pushMeta(t('Day start'), formatTimestamp(sheet.day_start))
  pushMeta(t('Day end'), formatTimestamp(sheet.day_end))
  if (generatedAt) {
    pushMeta(t('Generated at'), formatTimestamp(generatedAt))
  }
  if (options?.revisionId != null) {
    pushMeta(t('Statement version'), `#${options.revisionId}`)
  }

  for (const section of sections) {
    for (const line of section.lines) {
      rows.push(
        formatCsvRow([
          { value: section.title },
          { value: line.label },
          { value: line.value },
          { value: line.raw ?? '', numeric: line.raw != null },
        ])
      )
    }
  }

  for (const entry of legacyCoverage) {
    rows.push(
      formatCsvRow([
        { value: t('Historical coverage adjustments') },
        { value: formatTimestamp(entry.created_at) },
        {
          value: `${t('Pending coverage')} USD ${entry.before_usd} → ${entry.after_usd}`,
        },
        { value: entry.after_usd, numeric: true },
      ])
    )
  }

  if (isAdmin) {
    rows.push(
      formatCsvRow([
        { value: t('Admin audit details') },
        { value: t('Batch') },
        { value: sheet.batch_id ?? '' },
        { value: '' },
      ])
    )
    rows.push(
      formatCsvRow([
        { value: t('Admin audit details') },
        { value: t('Event watermark') },
        { value: String(sheet.event_watermark ?? '') },
        { value: '' },
      ])
    )
    if (
      (options?.sources && options.sources.length > 0) ||
      options?.revisionId != null
    ) {
      const sourceText = formatSettlementSources(options?.sources, t)
      rows.push(
        formatCsvRow([
          { value: t('Admin audit details') },
          { value: t('Source records') },
          { value: sourceText },
          { value: '' },
        ])
      )
    }
  }

  return `\uFEFF${rows.join('\r\n')}\r\n`
}

export function getEarningsTextTone(
  raw: string | undefined
): string | undefined {
  if (isNegativeAmount(raw)) return 'text-destructive'
  if (isPositiveDecimalUsd(raw)) return 'text-emerald-600 dark:text-emerald-400'
  return undefined
}

export function resolveSettlementVersion(
  sheet: SettlementSheet,
  selectedVersion: string
) {
  const revisions = sheet.revisions ?? []
  const revision =
    selectedVersion === 'latest'
      ? revisions.at(-1)
      : revisions.find((r) => String(r.id) === selectedVersion)
  const activeSheet = revision?.after ?? sheet
  const generatedAt = revision?.created_at || sheet.generated_at
  return { revisions, revision, activeSheet, generatedAt }
}

/** Builds a self-contained, HTML-escaped A4 print document for Save as PDF. */
export function buildSettlementSheetPrintHtml(
  sheet: SettlementSheet,
  t: TFunction,
  locale: string | undefined,
  options?: SettlementPrintHtmlOptions
): string {
  return buildSettlementPrintHtmlDocument({
    sheet,
    sections: buildSettlementSections(t, sheet, locale),
    sourceText: formatSettlementSources(options?.sources, t),
    t,
    locale,
    formatMoney: (value) => formatSettlementMoney(value, locale),
    options,
  })
}
