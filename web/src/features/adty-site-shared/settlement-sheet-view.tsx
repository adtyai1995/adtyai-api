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
  AlertTriangle,
  Calendar,
  CheckCircle2,
  ChevronDown,
  ChevronRight,
  Download,
  FileSpreadsheet,
  Printer,
} from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'

import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Switch } from '@/components/ui/switch'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'
import { cn } from '@/lib/utils'

import {
  buildSettlementSections,
  buildSettlementSheetCsv,
  buildSettlementSheetPrintHtml,
  filterVisibleLines,
  formatSettlementMoney,
  getEarningsTextTone,
  isNegativeAmount,
  isOwnerSelfUseAllZero,
  resolveSettlementVersion,
  triggerCsvDownload,
  triggerPrintHtml,
  type SettlementLine,
} from './settlement-sheet'
import type { SettlementSheet } from './settlement-types'

function SectionRows({
  lines,
  hideZeroRows,
  emptyLabel,
}: {
  lines: SettlementLine[]
  hideZeroRows: boolean
  emptyLabel: string
}) {
  const visible = filterVisibleLines(lines, hideZeroRows)
  if (visible.length === 0) {
    return (
      <p className='text-muted-foreground px-4 py-4 text-sm'>{emptyLabel}</p>
    )
  }
  return (
    <dl className='divide-y'>
      {visible.map((line) => {
        const negative = isNegativeAmount(line.raw)
        return (
          <div
            key={line.id}
            className='flex items-baseline justify-between gap-4 px-4 py-2.5 text-sm'
          >
            <dt className='text-muted-foreground'>{line.label}</dt>
            <dd
              className={cn(
                'text-right font-medium tabular-nums',
                negative && 'text-destructive',
                !negative &&
                  line.tone === 'warning' &&
                  'text-amber-600 dark:text-amber-400'
              )}
              data-negative={negative ? 'true' : undefined}
            >
              {line.value}
            </dd>
          </div>
        )
      })}
    </dl>
  )
}

function CollapsibleSectionCard({
  title,
  defaultOpen,
  badge,
  children,
}: {
  title: string
  defaultOpen: boolean
  badge?: ReactNode
  children: ReactNode
}) {
  const [open, setOpen] = useState(defaultOpen)
  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <Card className='gap-0 py-0'>
        <CollapsibleTrigger
          render={
            <button
              type='button'
              className='hover:bg-muted/40 focus-visible:ring-ring/50 flex w-full items-center justify-between gap-3 px-4 py-3 text-left transition-colors outline-none focus-visible:ring-3'
            />
          }
        >
          <span className='flex items-center gap-2 text-sm font-semibold'>
            {open ? (
              <ChevronDown className='text-muted-foreground size-4 shrink-0' />
            ) : (
              <ChevronRight className='text-muted-foreground size-4 shrink-0' />
            )}
            <span>{title}</span>
          </span>
          {badge}
        </CollapsibleTrigger>
        <CollapsibleContent className='border-t'>{children}</CollapsibleContent>
      </Card>
    </Collapsible>
  )
}

export type SettlementSheetLinesProps = {
  sheet: SettlementSheet
  admin?: boolean
  siteName?: string
  selectedVersion?: string
  onSelectedVersionChange?: (version: string) => void
  hideZeroRows?: boolean
  onHideZeroRowsChange?: (hide: boolean) => void
  showInlineControls?: boolean
}

export function SettlementSheetLines({
  sheet,
  admin,
  siteName,
  selectedVersion: controlledVersion,
  onSelectedVersionChange,
  hideZeroRows: controlledHideZero,
  onHideZeroRowsChange,
  showInlineControls = true,
}: SettlementSheetLinesProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [internalVersion, setInternalVersion] = useState('latest')
  const [internalHideZero, setInternalHideZero] = useState(false)

  const selectedVersion = controlledVersion ?? internalVersion
  const setSelectedVersion = onSelectedVersionChange ?? setInternalVersion
  const hideZeroRows = controlledHideZero ?? internalHideZero
  const setHideZeroRows = onHideZeroRowsChange ?? setInternalHideZero

  const isAdmin = Boolean(admin)
  const { revisions, revision, activeSheet, generatedAt } =
    resolveSettlementVersion(sheet, selectedVersion)

  const money = (value: string | undefined) =>
    formatSettlementMoney(value, locale)
  const partnerReferralRaw = activeSheet.partner_referral_earning_usd ?? '0'
  const sections = buildSettlementSections(t, activeSheet, locale)
  const regularSections = sections.filter(
    (section) => section.id !== 'owner-self-use'
  )
  const selfUseSection = sections.find(
    (section) => section.id === 'owner-self-use'
  )
  const allSelfUseZero = isOwnerSelfUseAllZero(activeSheet)

  let siteLabel = ''
  if (siteName) {
    siteLabel = siteName
  } else if (isAdmin) {
    siteLabel = `${t('Site ID')} #${activeSheet.site_id}`
  }

  let revisionBadgeLabel = ''
  if (revision) {
    revisionBadgeLabel =
      selectedVersion === 'latest'
        ? `${t('Latest')} · #${revision.id}`
        : `#${revision.id}`
  } else if (sheet.legacy_coverage?.length) {
    revisionBadgeLabel = t('Recorded statement')
  } else if (revisions.length > 0) {
    revisionBadgeLabel = t('Original')
  }

  const handleExportCsv = () => {
    const csv = buildSettlementSheetCsv(activeSheet, t, locale, {
      admin: isAdmin,
      siteName,
      generatedAt,
      revisionId: revision?.id,
      sources: isAdmin ? revision?.sources : undefined,
      legacyCoverage: sheet.legacy_coverage,
    })
    triggerCsvDownload(csv, activeSheet.business_day)
  }

  const handleSavePdf = () => {
    const html = buildSettlementSheetPrintHtml(activeSheet, t, locale, {
      admin: isAdmin,
      siteName,
      generatedAt,
      revisionId: revision?.id,
      sources: isAdmin ? revision?.sources : undefined,
      legacyCoverage: sheet.legacy_coverage,
    })
    triggerPrintHtml(
      html,
      `${t('Settlement sheet')}-${activeSheet.business_day}`
    )
  }

  const anomalyCount = activeSheet.anomaly_count ?? 0
  const kpiCards = [
    {
      label: t('Customer consumption'),
      raw: activeSheet.consumption_usd,
      negative: isNegativeAmount(activeSheet.consumption_usd),
      className: undefined,
    },
    {
      label: t('Supply cost'),
      raw: activeSheet.supply_cost_usd,
      negative: isNegativeAmount(activeSheet.supply_cost_usd),
      className: undefined,
    },
    {
      label: t('Settlement spread'),
      raw: activeSheet.spread_usd,
      negative: isNegativeAmount(activeSheet.spread_usd),
      className: undefined,
    },
    {
      label: t('Partner referral commission'),
      raw: partnerReferralRaw,
      negative: isNegativeAmount(partnerReferralRaw),
      className: undefined,
    },
    {
      label: t('Earnings change'),
      raw: activeSheet.earnings_delta_usd,
      negative: isNegativeAmount(activeSheet.earnings_delta_usd),
      className: getEarningsTextTone(activeSheet.earnings_delta_usd),
      spanClass: 'col-span-2 lg:col-span-1',
    },
  ]

  return (
    <div className='flex flex-col gap-4'>
      {showInlineControls && (
        <Card size='sm' className='print:hidden'>
          <CardContent className='flex flex-wrap items-center justify-between gap-3'>
            <div className='flex flex-wrap items-center gap-3'>
              {revisions.length > 0 && (
                <div className='flex items-center gap-2'>
                  <Label
                    htmlFor='inline-settlement-version'
                    className='text-muted-foreground text-xs font-medium'
                  >
                    {t('Statement version')}
                  </Label>
                  <NativeSelect
                    id='inline-settlement-version'
                    aria-label={t('Statement version')}
                    value={selectedVersion}
                    onChange={(e) => setSelectedVersion(e.target.value)}
                  >
                    <NativeSelectOption value='latest'>
                      {t('Latest')}
                    </NativeSelectOption>
                    <NativeSelectOption value='original'>
                      {sheet.legacy_coverage?.length
                        ? t('Recorded statement')
                        : t('Original')}
                    </NativeSelectOption>
                    {revisions.map((r) => (
                      <NativeSelectOption key={r.id} value={String(r.id)}>
                        {`#${r.id} · ${formatTimestamp(r.created_at)}`}
                      </NativeSelectOption>
                    ))}
                  </NativeSelect>
                </div>
              )}
              <div className='flex items-center gap-2'>
                <Switch
                  id='inline-settlement-hide-zero'
                  checked={hideZeroRows}
                  onCheckedChange={setHideZeroRows}
                />
                <Label
                  htmlFor='inline-settlement-hide-zero'
                  className='cursor-pointer text-xs font-medium'
                >
                  {t('Hide zero rows')}
                </Label>
              </div>
            </div>
            <div className='flex items-center gap-2'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={handleExportCsv}
              >
                <Download className='size-3.5' />
                {t('Export CSV')}
              </Button>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={handleSavePdf}
              >
                <Printer className='size-3.5' />
                {t('Save as PDF')}
              </Button>
            </div>
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader className='flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between'>
          <div className='flex items-start gap-3'>
            <div className='bg-muted/60 text-muted-foreground mt-0.5 flex size-9 shrink-0 items-center justify-center rounded-lg border'>
              <FileSpreadsheet className='size-4' />
            </div>
            <div className='flex flex-col gap-1'>
              <CardTitle className='text-base font-semibold tracking-tight tabular-nums sm:text-lg'>
                {`${t('Daily settlement statement')} · ${activeSheet.business_day}`}
              </CardTitle>
              <CardDescription className='flex flex-wrap items-center gap-x-3 gap-y-1 text-xs'>
                {siteLabel && (
                  <span className='text-foreground/80 font-medium'>
                    {siteLabel}
                  </span>
                )}
                <span>{activeSheet.timezone}</span>
                <span className='inline-flex items-center gap-1 tabular-nums'>
                  <Calendar className='size-3 shrink-0' />
                  {`${formatTimestamp(activeSheet.day_start)} – ${formatTimestamp(activeSheet.day_end)}`}
                </span>
                {generatedAt ? (
                  <span className='tabular-nums'>
                    {`${t('Generated at')}: ${formatTimestamp(generatedAt)}`}
                  </span>
                ) : null}
              </CardDescription>
            </div>
          </div>
          <div className='flex flex-wrap items-center gap-2'>
            {anomalyCount > 0 ? (
              <Badge variant='destructive' className='tabular-nums'>
                <AlertTriangle />
                {`${t('Anomalies')}: ${anomalyCount}`}
              </Badge>
            ) : (
              <Badge
                variant='outline'
                className='border-emerald-500/30 bg-emerald-500/10 text-emerald-700 dark:text-emerald-400'
              >
                <CheckCircle2 />
                {t('No anomalies')}
              </Badge>
            )}
            {revisionBadgeLabel && (
              <Badge variant='secondary' className='tabular-nums'>
                {revisionBadgeLabel}
              </Badge>
            )}
          </div>
        </CardHeader>
      </Card>

      <dl
        aria-label={t('Settlement sheet')}
        className='border-border bg-border grid grid-cols-2 gap-px overflow-hidden rounded-[14px] border lg:grid-cols-5'
      >
        {kpiCards.map((kpi) => (
          <div
            key={kpi.label}
            className={cn(
              'bg-card flex flex-col gap-2 px-5 py-4',
              kpi.spanClass
            )}
          >
            <dt className='text-dim text-[12px] leading-none'>{kpi.label}</dt>
            <dd
              className={cn(
                'font-display text-[22px] leading-tight font-extrabold tracking-[-0.02em] tabular-nums',
                kpi.className ?? (kpi.negative && 'text-destructive')
              )}
              data-negative={kpi.negative ? 'true' : undefined}
            >
              {money(kpi.raw)}
            </dd>
          </div>
        ))}
      </dl>

      <div className='grid gap-4 lg:grid-cols-2'>
        {regularSections.map((section) => (
          <Card key={section.id} className='gap-0 py-0'>
            <CardHeader className='border-b py-3'>
              <CardTitle className='text-sm font-semibold'>
                {section.title}
              </CardTitle>
            </CardHeader>
            <CardContent className='p-0'>
              <SectionRows
                lines={section.lines}
                hideZeroRows={hideZeroRows}
                emptyLabel={t('All items in this section are zero')}
              />
            </CardContent>
          </Card>
        ))}

        {selfUseSection && (
          <CollapsibleSectionCard
            key={`self-use-${activeSheet.id}-${selectedVersion}-${allSelfUseZero ? 'zero' : 'active'}`}
            title={selfUseSection.title}
            defaultOpen={!allSelfUseZero}
            badge={
              allSelfUseZero ? (
                <Badge variant='secondary' className='text-muted-foreground'>
                  {t('All zero')}
                </Badge>
              ) : undefined
            }
          >
            <SectionRows
              lines={selfUseSection.lines}
              hideZeroRows={hideZeroRows}
              emptyLabel={t('All items in this section are zero')}
            />
          </CollapsibleSectionCard>
        )}
      </div>

      {!!sheet.legacy_coverage?.length && (
        <CollapsibleSectionCard
          key={`legacy-${sheet.id}`}
          title={t('Historical coverage adjustments')}
          defaultOpen={false}
          badge={
            <Badge variant='outline' className='tabular-nums'>
              {sheet.legacy_coverage.length}
            </Badge>
          }
        >
          <ul className='divide-y text-sm'>
            {sheet.legacy_coverage.map((entry) => (
              <li
                key={entry.id}
                className='flex flex-wrap items-baseline justify-between gap-2 px-4 py-2.5'
              >
                <span className='text-muted-foreground tabular-nums'>
                  {formatTimestamp(entry.created_at)}
                </span>
                <span className='font-medium tabular-nums'>
                  {`${t('Pending coverage')} USD ${entry.before_usd} → ${entry.after_usd}`}
                </span>
              </li>
            ))}
          </ul>
        </CollapsibleSectionCard>
      )}

      {isAdmin && (
        <CollapsibleSectionCard
          key={`admin-audit-${activeSheet.id}-${selectedVersion}`}
          title={t('Admin audit details')}
          defaultOpen
        >
          <dl className='divide-y text-sm'>
            <div className='flex items-baseline justify-between gap-4 px-4 py-2.5'>
              <dt className='text-muted-foreground'>{t('Batch')}</dt>
              <dd className='text-right font-mono text-xs break-all'>
                {activeSheet.batch_id ?? ''}
              </dd>
            </div>
            <div className='flex items-baseline justify-between gap-4 px-4 py-2.5'>
              <dt className='text-muted-foreground'>{t('Event watermark')}</dt>
              <dd className='text-right font-mono text-xs tabular-nums'>
                {String(activeSheet.event_watermark ?? '')}
              </dd>
            </div>
            {revision && (
              <div className='flex flex-col gap-1 px-4 py-2.5 sm:flex-row sm:items-baseline sm:justify-between sm:gap-4'>
                <dt className='text-muted-foreground shrink-0'>
                  {t('Source records')}
                </dt>
                <dd className='text-right font-mono text-xs break-all'>
                  {(revision.sources?.length ?? 0) > 0
                    ? revision.sources?.join(', ')
                    : t('None')}
                </dd>
              </div>
            )}
          </dl>
        </CollapsibleSectionCard>
      )}
    </div>
  )
}
