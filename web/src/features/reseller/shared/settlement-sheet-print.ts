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

import { downloadCsvFile } from '@/lib/csv'
import { formatTimestamp } from '@/lib/format'
import { escapeHtml } from '@/lib/html-escape'
import { isNegativeAmount } from '@/lib/money-bigint'

import type { SettlementSection, SettlementPrintHtmlOptions } from './settlement-sheet'
import type { SettlementSheet } from './settlement-types'

function isPositiveAmount(value: string | undefined): boolean {
  const parsed = Number(value ?? 0)
  return Number.isFinite(parsed) && parsed > 0
}

function getEarningsPrintTone(raw: string | undefined): string {
  if (isNegativeAmount(raw)) return 'neg'
  if (isPositiveAmount(raw)) return 'pos'
  return ''
}

export function buildSettlementPrintHtmlDocument(params: {
  sheet: SettlementSheet
  sections: SettlementSection[]
  t: TFunction
  locale: string | undefined
  formatMoney: (value: string | undefined) => string
  options?: SettlementPrintHtmlOptions
}): string {
  const { sheet, sections, t, locale, formatMoney: money, options } = params
  const isAdmin = Boolean(options?.admin)
  const generatedAt = options?.generatedAt ?? sheet.generated_at
  const legacyCoverage = options?.legacyCoverage ?? sheet.legacy_coverage ?? []

  let siteLabel = ''
  if (options?.siteName) {
    siteLabel = options.siteName
  } else if (isAdmin) {
    siteLabel = `${t('Site ID')} #${sheet.site_id}`
  }

  const anomalyCount = sheet.anomaly_count ?? 0
  const anomalyBadge =
    anomalyCount > 0
      ? `<span class="badge badge-danger">${escapeHtml(`${t('Anomalies')}: ${anomalyCount}`)}</span>`
      : `<span class="badge badge-ok">${escapeHtml(t('No anomalies'))}</span>`

  const revisionBadge =
    options?.revisionId != null
      ? `<span class="badge badge-muted">${escapeHtml(`${t('Statement version')} #${options.revisionId}`)}</span>`
      : ''

  const kpis: Array<{
    label: string
    value: string
    toneClass: string
  }> = [
    {
      label: t('Customer consumption'),
      value: money(sheet.consumption_usd),
      toneClass: isNegativeAmount(sheet.consumption_usd) ? 'neg' : '',
    },
    {
      label: t('Supply cost'),
      value: money(sheet.supply_cost_usd),
      toneClass: isNegativeAmount(sheet.supply_cost_usd) ? 'neg' : '',
    },
    {
      label: t('Settlement spread'),
      value: money(sheet.spread_usd),
      toneClass: isNegativeAmount(sheet.spread_usd) ? 'neg' : '',
    },
    {
      label: t('Partner referral commission'),
      value: money(sheet.partner_referral_earning_usd),
      toneClass: isNegativeAmount(sheet.partner_referral_earning_usd)
        ? 'neg'
        : '',
    },
    {
      label: t('Earnings change'),
      value: money(sheet.earnings_delta_usd),
      toneClass: getEarningsPrintTone(sheet.earnings_delta_usd),
    },
  ]

  const kpiHtml = kpis
    .map(
      (kpi) =>
        `<div class="kpi"><div class="kpi-label">${escapeHtml(kpi.label)}</div><div class="kpi-value ${kpi.toneClass}">${escapeHtml(kpi.value)}</div></div>`
    )
    .join('')

  const sectionsHtml = sections
    .map((section) => {
      const rowsHtml = section.lines
        .map((line) => {
          const isNeg = isNegativeAmount(line.raw)
          let cls = 'val'
          if (isNeg) cls = 'val neg'
          else if (line.tone === 'warning') cls = 'val warn'
          return `<tr><td class="lbl">${escapeHtml(line.label)}</td><td class="${cls}">${escapeHtml(line.value)}</td></tr>`
        })
        .join('')
      return `<section class="card"><h2>${escapeHtml(section.title)}</h2><table><tbody>${rowsHtml}</tbody></table></section>`
    })
    .join('')

  const legacyHtml =
    legacyCoverage.length > 0
      ? `<section class="card"><h2>${escapeHtml(t('Historical coverage adjustments'))}</h2><table><tbody>${legacyCoverage
          .map(
            (entry) =>
              `<tr><td class="lbl">${escapeHtml(formatTimestamp(entry.created_at))}</td><td class="val">${escapeHtml(`${t('Pending coverage')} USD ${entry.before_usd} → ${entry.after_usd}`)}</td></tr>`
          )
          .join('')}</tbody></table></section>`
      : ''

  let adminHtml = ''
  if (isAdmin) {
    const auditRows: string[] = [
      `<tr><td class="lbl">${escapeHtml(t('Batch'))}</td><td class="val mono">${escapeHtml(sheet.batch_id ?? '')}</td></tr>`,
      `<tr><td class="lbl">${escapeHtml(t('Event watermark'))}</td><td class="val mono">${escapeHtml(String(sheet.event_watermark ?? ''))}</td></tr>`,
    ]
    if (
      (options?.sources && options.sources.length > 0) ||
      options?.revisionId != null
    ) {
      const sourceText =
        options?.sources && options.sources.length > 0
          ? options.sources.join(', ')
          : t('None')
      auditRows.push(
        `<tr><td class="lbl">${escapeHtml(t('Source records'))}</td><td class="val mono wrap">${escapeHtml(sourceText)}</td></tr>`
      )
    }
    adminHtml = `<section class="card"><h2>${escapeHtml(t('Admin audit details'))}</h2><table><tbody>${auditRows.join('')}</tbody></table></section>`
  }

  const metaItems: string[] = []
  if (siteLabel) {
    metaItems.push(`<span>${escapeHtml(siteLabel)}</span>`)
  }
  metaItems.push(`<span>${escapeHtml(sheet.timezone)}</span>`)
  metaItems.push(
    `<span class="num">${escapeHtml(`${formatTimestamp(sheet.day_start)} – ${formatTimestamp(sheet.day_end)}`)}</span>`
  )
  if (generatedAt) {
    metaItems.push(
      `<span class="num">${escapeHtml(`${t('Generated at')}: ${formatTimestamp(generatedAt)}`)}</span>`
    )
  }

  const docTitle = `${t('Settlement sheet')}-${sheet.business_day}`
  const htmlLang = escapeHtml(locale || 'en')

  return `<!DOCTYPE html>
<html lang="${htmlLang}">
<head>
<meta charset="utf-8" />
<title>${escapeHtml(docTitle)}</title>
<style>
@page { size: A4 portrait; margin: 14mm; }
* { box-sizing: border-box; }
body { margin: 0; font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif; color: #111827; background: #ffffff; font-size: 12px; line-height: 1.45; }
.header { display: flex; justify-content: space-between; align-items: flex-start; gap: 12px; border-bottom: 1.5px solid #111827; padding-bottom: 10px; margin-bottom: 14px; }
h1 { margin: 0 0 4px 0; font-size: 17px; font-weight: 700; letter-spacing: -0.01em; }
.meta { display: flex; flex-wrap: wrap; gap: 4px 12px; color: #4b5563; font-size: 11px; }
.badges { display: flex; flex-wrap: wrap; gap: 6px; justify-content: flex-end; }
.badge { display: inline-block; padding: 2px 8px; border-radius: 999px; font-size: 10.5px; font-weight: 600; border: 1px solid #d1d5db; }
.badge-ok { color: #047857; border-color: #a7f3d0; background: #ecfdf5; }
.badge-danger { color: #b91c1c; border-color: #fecaca; background: #fef2f2; }
.badge-muted { color: #374151; background: #f3f4f6; }
.kpis { display: grid; grid-template-columns: repeat(5, 1fr); gap: 8px; margin-bottom: 14px; }
.kpi { border: 1px solid #d1d5db; border-radius: 6px; padding: 8px 10px; break-inside: avoid; }
.kpi-label { font-size: 10.5px; color: #4b5563; margin-bottom: 4px; }
.kpi-value { font-size: 15px; font-weight: 700; font-variant-numeric: tabular-nums; }
.card { border: 1px solid #d1d5db; border-radius: 6px; margin-bottom: 10px; overflow: hidden; break-inside: avoid; }
.card h2 { margin: 0; padding: 7px 10px; font-size: 12px; font-weight: 600; background: #f9fafb; border-bottom: 1px solid #e5e7eb; }
table { width: 100%; border-collapse: collapse; }
tr + tr td { border-top: 1px solid #f3f4f6; }
td { padding: 5px 10px; vertical-align: top; }
.lbl { color: #4b5563; }
.val { text-align: right; font-weight: 500; font-variant-numeric: tabular-nums; white-space: nowrap; }
.num { font-variant-numeric: tabular-nums; }
.neg { color: #b91c1c; }
.pos { color: #047857; }
.warn { color: #b45309; }
.mono { font-family: ui-monospace, SFMono-Regular, Menlo, Monaco, Consolas, monospace; font-size: 11px; }
.wrap { white-space: normal; word-break: break-all; }
</style>
</head>
<body>
<header class="header">
  <div>
    <h1>${escapeHtml(`${t('Daily settlement statement')} · ${sheet.business_day}`)}</h1>
    <div class="meta">${metaItems.join('')}</div>
  </div>
  <div class="badges">${anomalyBadge}${revisionBadge}</div>
</header>
<div class="kpis">${kpiHtml}</div>
${sectionsHtml}
${legacyHtml}
${adminHtml}
</body>
</html>`
}

export function triggerCsvDownload(csv: string, businessDay: string) {
  downloadCsvFile(`settlement-sheet-${businessDay}.csv`, csv)
}

export function triggerPrintHtml(html: string, title: string) {
  if (typeof window === 'undefined' || typeof document === 'undefined') return
  const previousTitle = document.title
  document.title = title

  const iframe = document.createElement('iframe')
  iframe.setAttribute('aria-hidden', 'true')
  iframe.style.position = 'fixed'
  iframe.style.right = '0'
  iframe.style.bottom = '0'
  iframe.style.width = '0'
  iframe.style.height = '0'
  iframe.style.border = '0'
  iframe.style.visibility = 'hidden'

  let cleaned = false
  let fallbackTimer = 0
  const cleanup = () => {
    if (cleaned) return
    cleaned = true
    window.clearTimeout(fallbackTimer)
    window.removeEventListener('afterprint', cleanup)
    try {
      iframe.contentWindow?.removeEventListener('afterprint', cleanup)
    } catch {
      // Ignore detached frame access errors during teardown.
    }
    document.title = previousTitle
    iframe.remove()
  }

  fallbackTimer = window.setTimeout(cleanup, 60_000)

  const handleLoad = () => {
    const win = iframe.contentWindow
    if (!win) {
      cleanup()
      window.print()
      return
    }
    win.addEventListener('afterprint', cleanup, { once: true })
    window.addEventListener('afterprint', cleanup, { once: true })
    try {
      win.focus()
      win.print()
    } catch {
      cleanup()
      window.print()
    }
  }

  iframe.addEventListener('load', handleLoad, { once: true })
  iframe.srcdoc = html
  document.body.append(iframe)
}
