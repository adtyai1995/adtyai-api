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
import { skipToken } from '@tanstack/react-query'
import { Calendar, Download, Printer, RotateCcw } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { Button } from '@/components/ui/button'
import { Card, CardContent } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Separator } from '@/components/ui/separator'
import { Skeleton } from '@/components/ui/skeleton'
import { Switch } from '@/components/ui/switch'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { toIntlLocale } from '@/i18n/languages'
import { formatTimestamp } from '@/lib/format'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  buildSettlementSheetCsv,
  buildSettlementSheetPrintHtml,
  resolveSettlementVersion,
  triggerCsvDownload,
  triggerPrintHtml,
} from './settlement-sheet'
import {
  SettlementSheetLines,
  type SettlementSheetLinesProps,
} from './settlement-sheet-view'
import type { SettlementPage, SettlementSheet } from './settlement-types'

export { SettlementSheetLines, type SettlementSheetLinesProps }

export type SettlementBrowserProps = {
  scope: readonly unknown[]
  siteId?: number
  siteName?: string
  admin?: boolean
  list: (page: number, day: string, siteId?: number) => Promise<SettlementPage>
  detail: (id: number, siteId?: number) => Promise<SettlementSheet>
}

export function SettlementBrowser({
  scope,
  siteId,
  siteName,
  admin,
  list,
  detail,
}: SettlementBrowserProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const [page, setPage] = useState(1)
  const [day, setDay] = useState('')
  const [filter, setFilter] = useState('')
  const [selected, setSelected] = useState(0)
  const [hideZeroRows, setHideZeroRows] = useState(false)
  const [versionChoice, setVersionChoice] = useState<{
    sheetId: number
    value: string
  }>({ sheetId: 0, value: 'latest' })

  const isAdmin = Boolean(admin)
  let site = siteId
  if (isAdmin) {
    site = filter ? Number(filter) : undefined
  }

  const query = useAuthQuery({
    queryKey: [...scope, 'page', site, page, day],
    queryFn: () => list(page, day, site),
  })
  const rows = query.data?.items ?? []
  const current = rows.find((row) => row.id === selected) ?? rows[0]

  const item = useAuthQuery({
    queryKey: [...scope, 'detail', site, current?.id],
    queryFn: current ? () => detail(current.id, site) : skipToken,
  })

  const currentId = current?.id ?? 0
  const selectedVersion =
    versionChoice.sheetId === currentId ? versionChoice.value : 'latest'
  const setSelectedVersion = (value: string) =>
    setVersionChoice({ sheetId: currentId, value })

  const detailSheet = current ? item.data : undefined
  const resolved = detailSheet
    ? resolveSettlementVersion(detailSheet, selectedVersion)
    : undefined
  const revisions = resolved?.revisions ?? []

  const handleExportCsv = () => {
    if (!detailSheet || !resolved) return
    const csv = buildSettlementSheetCsv(resolved.activeSheet, t, locale, {
      admin: isAdmin,
      siteName,
      generatedAt: resolved.generatedAt,
      revisionId: resolved.revision?.id,
      sources: isAdmin ? resolved.revision?.sources : undefined,
      legacyCoverage: detailSheet.legacy_coverage,
    })
    triggerCsvDownload(csv, resolved.activeSheet.business_day)
  }

  const handleSavePdf = () => {
    if (!detailSheet || !resolved) return
    const html = buildSettlementSheetPrintHtml(
      resolved.activeSheet,
      t,
      locale,
      {
        admin: isAdmin,
        siteName,
        generatedAt: resolved.generatedAt,
        revisionId: resolved.revision?.id,
        sources: isAdmin ? resolved.revision?.sources : undefined,
        legacyCoverage: detailSheet.legacy_coverage,
      }
    )
    triggerPrintHtml(
      html,
      `${t('Settlement sheet')}-${resolved.activeSheet.business_day}`
    )
  }

  return (
    <section className='flex flex-col gap-4'>
      <Card size='sm' className='print:hidden'>
        <CardContent className='flex flex-col gap-3'>
          <div className='flex flex-wrap items-end gap-3'>
            <div className='flex flex-col gap-1.5'>
              <Label
                htmlFor='settlement-date-filter'
                className='text-muted-foreground text-xs font-medium'
              >
                <Calendar className='size-3.5' />
                {t('Date')}
              </Label>
              <div className='flex items-center gap-1.5'>
                <Input
                  id='settlement-date-filter'
                  type='date'
                  className='h-8 w-40'
                  value={day}
                  onChange={(e) => {
                    setDay(e.target.value)
                    setPage(1)
                  }}
                />
                {day && (
                  <Button
                    type='button'
                    variant='ghost'
                    size='icon-sm'
                    aria-label={t('Clear')}
                    title={t('Clear')}
                    onClick={() => {
                      setDay('')
                      setPage(1)
                    }}
                  >
                    <RotateCcw className='size-3.5' />
                  </Button>
                )}
              </div>
            </div>

            {isAdmin && (
              <div className='flex flex-col gap-1.5'>
                <Label
                  htmlFor='settlement-site-filter'
                  className='text-muted-foreground text-xs font-medium'
                >
                  {t('Site ID')}
                </Label>
                <Input
                  id='settlement-site-filter'
                  type='number'
                  min={1}
                  className='h-8 w-28 tabular-nums'
                  value={filter}
                  onChange={(e) => {
                    setFilter(e.target.value)
                    setPage(1)
                  }}
                />
              </div>
            )}

            {rows.length > 0 && current && (
              <div className='flex flex-col gap-1.5'>
                <Label
                  htmlFor='settlement-sheet-select'
                  className='text-muted-foreground text-xs font-medium'
                >
                  {t('Settlement sheet')}
                </Label>
                <NativeSelect
                  id='settlement-sheet-select'
                  aria-label={t('Settlement sheet')}
                  value={String(current.id)}
                  onChange={(e) => setSelected(Number(e.target.value))}
                >
                  {rows.map((row) => (
                    <NativeSelectOption key={row.id} value={row.id}>
                      {isAdmin
                        ? `${t('Site ID')} ${row.site_id} · ${row.business_day}`
                        : row.business_day}
                    </NativeSelectOption>
                  ))}
                </NativeSelect>
              </div>
            )}

            {revisions.length > 0 && detailSheet && (
              <div className='flex flex-col gap-1.5'>
                <Label
                  htmlFor='settlement-version-select'
                  className='text-muted-foreground text-xs font-medium'
                >
                  {t('Statement version')}
                </Label>
                <NativeSelect
                  id='settlement-version-select'
                  aria-label={t('Statement version')}
                  value={selectedVersion}
                  onChange={(e) => setSelectedVersion(e.target.value)}
                >
                  <NativeSelectOption value='latest'>
                    {t('Latest')}
                  </NativeSelectOption>
                  <NativeSelectOption value='original'>
                    {detailSheet.legacy_coverage?.length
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
          </div>

          <Separator />

          <div className='flex flex-wrap items-center justify-between gap-3'>
            <div className='flex items-center gap-2'>
              <Switch
                id='settlement-hide-zero-rows'
                checked={hideZeroRows}
                onCheckedChange={setHideZeroRows}
              />
              <Label
                htmlFor='settlement-hide-zero-rows'
                className='cursor-pointer text-xs font-medium'
              >
                {t('Hide zero rows')}
              </Label>
            </div>

            <div className='flex flex-wrap items-center gap-2'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={!detailSheet}
                onClick={handleExportCsv}
              >
                <Download className='size-3.5' />
                {t('Export CSV')}
              </Button>
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={!detailSheet}
                onClick={handleSavePdf}
              >
                <Printer className='size-3.5' />
                {t('Save as PDF')}
              </Button>
            </div>
          </div>
        </CardContent>
      </Card>

      {query.isPending && <Skeleton className='h-48 w-full rounded-xl' />}

      {query.isError && (
        <ErrorState
          description={getServerErrorMessage(query.error)}
          onRetry={() => void query.refetch()}
        />
      )}

      {query.isSuccess && rows.length === 0 && (
        <EmptyState className='min-h-24' title={t('No settlement sheet yet')} />
      )}

      {item.isError && (
        <ErrorState
          description={getServerErrorMessage(item.error)}
          onRetry={() => void item.refetch()}
        />
      )}

      {current && item.isPending && (
        <Skeleton className='h-64 w-full rounded-xl' />
      )}

      {current && detailSheet && (
        <SettlementSheetLines
          key={current.id}
          sheet={detailSheet}
          admin={isAdmin}
          siteName={siteName}
          selectedVersion={selectedVersion}
          onSelectedVersionChange={setSelectedVersion}
          hideZeroRows={hideZeroRows}
          onHideZeroRowsChange={setHideZeroRows}
          showInlineControls={false}
        />
      )}

      {((query.data?.total ?? 0) > 20 || page > 1) && (
        <div className='flex gap-2 print:hidden'>
          <Button
            type='button'
            variant='outline'
            disabled={page === 1}
            onClick={() => setPage(page - 1)}
          >
            {t('Previous page')}
          </Button>
          <Button
            type='button'
            variant='outline'
            disabled={page * 20 >= (query.data?.total ?? 0)}
            onClick={() => setPage(page + 1)}
          >
            {t('Next page')}
          </Button>
        </div>
      )}
    </section>
  )
}
