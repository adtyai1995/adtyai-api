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
import { ChevronDown, ChevronUp, RefreshCw } from 'lucide-react'
import { useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { CopyButton } from '@/components/copy-button'
import { Dialog } from '@/components/dialog'
import { StatusBadge, type StatusBadgeProps } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import dayjs from '@/lib/dayjs'
import { formatDateTimeStr, formatTimestampToDate } from '@/lib/format'
import { createServerError, getServerMessage } from '@/lib/server-error-message'

import {
  getCodexResetCredits,
  resetCodexUsage,
  type CodexResetCreditsResponse,
} from '../../api'

type CodexRateLimitWindow = {
  used_percent?: number
  reset_at?: number
  reset_after_seconds?: number
  limit_window_seconds?: number
}

type CodexRateLimit = {
  plan_type?: string
  allowed?: boolean
  limit_reached?: boolean
  primary_window?: CodexRateLimitWindow
  secondary_window?: CodexRateLimitWindow
}

type CodexAdditionalRateLimit = {
  limit_name?: string
  metered_feature?: string
  rate_limit?: CodexRateLimit
  primary_window?: CodexRateLimitWindow
  secondary_window?: CodexRateLimitWindow
}

type CodexResetCredit = {
  id?: string
  reset_type?: string
  status?: string
  granted_at?: string | null
  expires_at?: string | null
  redeemed_at?: string | null
  title?: string
}

type CodexUsagePayload = {
  plan_type?: string
  user_id?: string
  email?: string
  rate_limit?: CodexRateLimit
  additional_rate_limits?: CodexAdditionalRateLimit[]
  rate_limit_reset_credits?: { available_count?: number }
  credits?: { overage_limit_reached?: boolean }
  spend_control?: { reached?: boolean }
}

export type CodexUsageDialogData = {
  success: boolean
  message?: string
  upstream_status?: number
  data?: Record<string, unknown>
}

type CodexUsageDialogProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  channelName?: string
  channelId?: number
  channelDisplayName?: string
  channelDisplayId?: string
  response: CodexUsageDialogData | null
  onRefresh?: () => void | Promise<void>
  isRefreshing?: boolean
}

function isFiniteNumber(value: unknown): value is number {
  return (
    value !== null &&
    value !== undefined &&
    value !== '' &&
    Number.isFinite(Number(value))
  )
}

function clampPercent(value: unknown): number {
  const n = Number(value)
  return Number.isFinite(n) ? Math.max(0, Math.min(100, n)) : 0
}

function formatResetTime(window?: CodexRateLimitWindow): string {
  if (!window) return '-'
  const ts = Number(window.reset_at)
  if (Number.isFinite(ts) && ts > 0) return formatTimestampToDate(ts)
  const after = Number(window.reset_after_seconds)
  if (Number.isFinite(after) && after > 0) {
    const hours = Math.floor(after / 3600)
    const mins = Math.floor((after % 3600) / 60)
    return hours > 0 ? `${hours}h ${mins}m` : `${mins}m`
  }
  return '-'
}

function formatIso(value: unknown): string {
  if (typeof value !== 'string' || !value.trim()) return '-'
  const d = dayjs(value)
  return d.isValid() ? formatDateTimeStr(d.toDate()) : value
}

function getPlanVariant(plan?: string): StatusBadgeProps['variant'] {
  const lower = (plan ?? '').toLowerCase()
  if (lower.includes('pro') || lower.includes('enterprise')) return 'info'
  if (lower.includes('plus') || lower.includes('team')) return 'success'
  return 'neutral'
}

type WindowRow = {
  key: string
  scope: string
  windowLabel: string
  usedPercent: number
  resetLabel: string
}

export function CodexUsageDialog({
  open,
  onOpenChange,
  channelName,
  channelId,
  channelDisplayName,
  channelDisplayId,
  response,
  onRefresh,
  isRefreshing,
}: CodexUsageDialogProps) {
  const { t } = useTranslation()
  const [showRawJson, setShowRawJson] = useState(false)
  const [showResetCredits, setShowResetCredits] = useState(false)
  const [resetCreditsResponse, setResetCreditsResponse] =
    useState<CodexResetCreditsResponse | null>(null)
  const [isLoadingResetCredits, setIsLoadingResetCredits] = useState(false)
  const [resetCreditsError, setResetCreditsError] = useState('')
  const [resetConfirmOpen, setResetConfirmOpen] = useState(false)
  const [isResetting, setIsResetting] = useState(false)
  const [resetActionError, setResetActionError] = useState('')
  const [resetActionMessage, setResetActionMessage] = useState('')
  const generationRef = useRef(0)

  const resetLocalState = useCallback(() => {
    generationRef.current += 1
    setShowRawJson(false)
    setShowResetCredits(false)
    setResetCreditsResponse(null)
    setResetCreditsError('')
    setIsLoadingResetCredits(false)
    setResetConfirmOpen(false)
    setIsResetting(false)
    setResetActionError('')
    setResetActionMessage('')
  }, [])

  useEffect(() => {
    resetLocalState()
  }, [channelId, open, resetLocalState])

  useEffect(() => {
    return () => {
      generationRef.current += 1
    }
  }, [])

  const payload = useMemo<CodexUsagePayload | null>(() => {
    const raw = response?.data
    return raw && typeof raw === 'object' ? (raw as CodexUsagePayload) : null
  }, [response?.data])

  const resetCreditsPayload = useMemo(() => {
    const raw = resetCreditsResponse?.data
    return raw && typeof raw === 'object'
      ? (raw as {
          credits?: CodexResetCredit[]
          available_count?: number
          total_earned_count?: number
        })
      : null
  }, [resetCreditsResponse?.data])

  const rateLimit = payload?.rate_limit
  const planType = payload?.plan_type ?? rateLimit?.plan_type ?? '-'
  const resetCredits =
    resetCreditsPayload?.available_count ??
    payload?.rate_limit_reset_credits?.available_count
  const canReset = isFiniteNumber(resetCredits) && Number(resetCredits) > 0

  const channelLabelName = channelDisplayName ?? channelName ?? '-'
  let idSuffix = ''
  if (channelDisplayId != null) {
    idSuffix = ` (#${channelDisplayId})`
  } else if (channelId) {
    idSuffix = ` (#${channelId})`
  }
  const channelLabel = `${channelLabelName}${idSuffix}`

  const windowRows = useMemo<WindowRow[]>(() => {
    const rows: WindowRow[] = []
    if (rateLimit?.primary_window) {
      rows.push({
        key: 'primary',
        scope: t('Default'),
        windowLabel: t('Primary Window'),
        usedPercent: clampPercent(rateLimit.primary_window.used_percent),
        resetLabel: formatResetTime(rateLimit.primary_window),
      })
    }
    if (rateLimit?.secondary_window) {
      rows.push({
        key: 'secondary',
        scope: t('Default'),
        windowLabel: t('Secondary Window'),
        usedPercent: clampPercent(rateLimit.secondary_window.used_percent),
        resetLabel: formatResetTime(rateLimit.secondary_window),
      })
    }
    for (const [idx, item] of (
      payload?.additional_rate_limits ?? []
    ).entries()) {
      const scope = item.limit_name || item.metered_feature || `#${idx + 1}`
      const primary = item.rate_limit?.primary_window ?? item.primary_window
      const secondary =
        item.rate_limit?.secondary_window ?? item.secondary_window
      if (primary) {
        rows.push({
          key: `add-${idx}-p`,
          scope,
          windowLabel: t('Primary Window'),
          usedPercent: clampPercent(primary.used_percent),
          resetLabel: formatResetTime(primary),
        })
      }
      if (secondary) {
        rows.push({
          key: `add-${idx}-s`,
          scope,
          windowLabel: t('Secondary Window'),
          usedPercent: clampPercent(secondary.used_percent),
          resetLabel: formatResetTime(secondary),
        })
      }
    }
    return rows
  }, [payload?.additional_rate_limits, rateLimit, t])

  const loadResetCredits = useCallback(
    async (force = false) => {
      if (!channelId) return
      if (isLoadingResetCredits || (!force && resetCreditsResponse)) return
      const generation = ++generationRef.current
      setIsLoadingResetCredits(true)
      setResetCreditsError('')
      try {
        const res = await getCodexResetCredits(channelId)
        if (generation !== generationRef.current) return
        if (!res.success) {
          throw createServerError(
            res,
            t('Failed to fetch reset credit details')
          )
        }
        setResetCreditsResponse(res)
      } catch (err) {
        if (generation !== generationRef.current) return
        setResetCreditsError(
          err instanceof Error
            ? err.message
            : t('Failed to fetch reset credit details')
        )
      } finally {
        if (generation === generationRef.current) {
          setIsLoadingResetCredits(false)
        }
      }
    },
    [channelId, isLoadingResetCredits, resetCreditsResponse, t]
  )

  const handleConfirmReset = async () => {
    if (!channelId || isResetting || !canReset) return
    const generation = ++generationRef.current
    setIsResetting(true)
    setResetActionError('')
    setResetActionMessage('')
    try {
      const res = await resetCodexUsage(channelId)
      if (generation !== generationRef.current) return
      if (!res.success) {
        throw createServerError(res, t('Failed to reset usage'))
      }
      setResetActionMessage(
        t('Reset completed. Latest usage has been refreshed.')
      )
      setResetConfirmOpen(false)
      await Promise.resolve(onRefresh?.())
      if (generation !== generationRef.current) return
      await loadResetCredits(true)
    } catch (err) {
      if (generation !== generationRef.current) return
      setResetActionError(
        err instanceof Error ? err.message : t('Failed to reset usage')
      )
    } finally {
      if (generation === generationRef.current) {
        setIsResetting(false)
      }
    }
  }

  const errorMessage =
    response?.success === false
      ? getServerMessage(response)?.trim() || t('Failed to fetch usage')
      : ''

  const rawJsonText = useMemo(() => {
    if (!response) return ''
    try {
      return JSON.stringify(response, null, 2)
    } catch {
      return String(response.data ?? '')
    }
  }, [response])

  const creditsList = resetCreditsPayload?.credits ?? []
  let allowedStatus: { label: string; variant: StatusBadgeProps['variant'] } = {
    label: t('Available'),
    variant: 'success',
  }
  if (rateLimit?.limit_reached === true) {
    allowedStatus = { label: t('Limit Reached'), variant: 'danger' }
  } else if (rateLimit?.allowed === false) {
    allowedStatus = { label: t('Restricted'), variant: 'warning' }
  }

  return (
    <Dialog
      open={open}
      onOpenChange={(nextOpen) => {
        if (!nextOpen) resetLocalState()
        onOpenChange(nextOpen)
      }}
      title={t('Codex Account & Usage')}
      contentClassName='sm:max-w-3xl'
      bodyClassName='space-y-4'
      footer={
        <div className='flex w-full items-center justify-between gap-2'>
          <div className='flex items-center gap-2'>
            {onRefresh && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={Boolean(isRefreshing)}
                onClick={() => void onRefresh()}
              >
                <RefreshCw
                  className={
                    isRefreshing ? 'size-3.5 animate-spin' : 'size-3.5'
                  }
                  aria-hidden
                />
                {t('Refresh')}
              </Button>
            )}
            {canReset && channelId && (
              <Button
                type='button'
                variant='secondary'
                size='sm'
                disabled={isResetting}
                onClick={() => setResetConfirmOpen(true)}
              >
                {t('Reset Usage')}
              </Button>
            )}
          </div>
          <Button
            type='button'
            variant='outline'
            onClick={() => onOpenChange(false)}
          >
            {t('Close')}
          </Button>
        </div>
      }
    >
      {errorMessage && (
        <div className='border-destructive/30 bg-destructive/10 text-destructive rounded-md border px-3 py-2 text-sm'>
          {errorMessage}
        </div>
      )}
      {resetActionError && (
        <div className='border-destructive/30 bg-destructive/10 text-destructive rounded-md border px-3 py-2 text-sm'>
          {resetActionError}
        </div>
      )}
      {resetActionMessage && (
        <div className='rounded-md border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-sm text-emerald-700 dark:text-emerald-300'>
          {resetActionMessage}
        </div>
      )}

      <div className='bg-muted/30 grid grid-cols-2 gap-3 rounded-lg border p-3 text-sm sm:grid-cols-3'>
        <div>
          <div className='text-muted-foreground text-xs'>{t('Channel')}</div>
          <div className='truncate font-medium'>{channelLabel}</div>
        </div>
        <div>
          <div className='text-muted-foreground text-xs'>{t('Plan')}</div>
          <div className='mt-0.5'>
            <StatusBadge
              label={planType}
              variant={getPlanVariant(planType)}
              size='sm'
              copyable={false}
            />
          </div>
        </div>
        <div>
          <div className='text-muted-foreground text-xs'>{t('Status')}</div>
          <div className='mt-0.5'>
            <StatusBadge
              label={allowedStatus.label}
              variant={allowedStatus.variant}
              size='sm'
              copyable={false}
            />
          </div>
        </div>
        <div>
          <div className='text-muted-foreground text-xs'>{t('Email')}</div>
          <div className='truncate font-mono text-xs'>
            {payload?.email || '-'}
          </div>
        </div>
        <div>
          <div className='text-muted-foreground text-xs'>{t('User ID')}</div>
          <div className='truncate font-mono text-xs'>
            {payload?.user_id || '-'}
          </div>
        </div>
        <div>
          <div className='text-muted-foreground text-xs'>
            {t('Reset Credits')}
          </div>
          <div className='font-mono font-medium'>
            {isFiniteNumber(resetCredits) ? String(resetCredits) : '-'}
          </div>
        </div>
      </div>

      {windowRows.length > 0 && (
        <div className='rounded-lg border'>
          <Table>
            <TableHeader>
              <TableRow>
                <TableHead>{t('Scope')}</TableHead>
                <TableHead>{t('Window')}</TableHead>
                <TableHead>{t('Usage')}</TableHead>
                <TableHead>{t('Reset Time')}</TableHead>
              </TableRow>
            </TableHeader>
            <TableBody>
              {windowRows.map((row) => (
                <TableRow key={row.key}>
                  <TableCell className='font-medium'>{row.scope}</TableCell>
                  <TableCell>{row.windowLabel}</TableCell>
                  <TableCell>
                    <div className='flex items-center gap-2'>
                      <div className='bg-muted h-1.5 w-20 overflow-hidden rounded-full'>
                        <div
                          className='bg-primary h-full rounded-full'
                          style={{ width: `${row.usedPercent}%` }}
                        />
                      </div>
                      <span className='font-mono text-xs'>
                        {row.usedPercent}%
                      </span>
                    </div>
                  </TableCell>
                  <TableCell className='text-muted-foreground font-mono text-xs'>
                    {row.resetLabel}
                  </TableCell>
                </TableRow>
              ))}
            </TableBody>
          </Table>
        </div>
      )}

      {channelId && (
        <Collapsible
          open={showResetCredits}
          onOpenChange={(next) => {
            setShowResetCredits(next)
            if (next) void loadResetCredits(false)
          }}
        >
          <CollapsibleTrigger className='hover:bg-muted/50 flex w-full items-center justify-between rounded-md border px-3 py-2 text-xs font-medium'>
            <span>{t('Reset Credits Details')}</span>
            {showResetCredits ? (
              <ChevronUp className='size-4' />
            ) : (
              <ChevronDown className='size-4' />
            )}
          </CollapsibleTrigger>
          <CollapsibleContent className='mt-2 space-y-2 rounded-md border p-3 text-xs'>
            {isLoadingResetCredits && (
              <p className='text-muted-foreground'>{t('Loading...')}</p>
            )}
            {resetCreditsError && (
              <p className='text-destructive'>{resetCreditsError}</p>
            )}
            {!isLoadingResetCredits &&
              !resetCreditsError &&
              creditsList.length === 0 && (
                <p className='text-muted-foreground'>{t('No data')}</p>
              )}
            {creditsList.length > 0 && (
              <div className='space-y-1.5'>
                {creditsList.map((credit, idx) => (
                  <div
                    key={credit.id || idx}
                    className='flex flex-wrap items-center justify-between gap-2 border-b pb-1.5 last:border-b-0 last:pb-0'
                  >
                    <span className='font-medium'>
                      {credit.title || credit.reset_type || `#${idx + 1}`}
                    </span>
                    <span className='text-muted-foreground font-mono'>
                      {credit.status || '-'} · {formatIso(credit.expires_at)}
                    </span>
                  </div>
                ))}
              </div>
            )}
          </CollapsibleContent>
        </Collapsible>
      )}

      {rawJsonText && (
        <Collapsible open={showRawJson} onOpenChange={setShowRawJson}>
          <div className='flex items-center justify-between rounded-md border px-3 py-2'>
            <CollapsibleTrigger className='flex flex-1 items-center gap-2 text-left text-xs font-medium'>
              {showRawJson ? (
                <ChevronUp className='size-4' />
              ) : (
                <ChevronDown className='size-4' />
              )}
              <span>{t('Raw Response')}</span>
            </CollapsibleTrigger>
            <CopyButton value={rawJsonText} />
          </div>
          <CollapsibleContent className='mt-2'>
            <pre className='bg-muted max-h-60 overflow-auto rounded-md border p-3 font-mono text-xs'>
              {rawJsonText}
            </pre>
          </CollapsibleContent>
        </Collapsible>
      )}

      <ConfirmDialog
        open={resetConfirmOpen}
        onOpenChange={setResetConfirmOpen}
        title={t('Reset Codex Usage')}
        desc={t('Consume one reset credit to clear active rate limit windows?')}
        confirmText={t('Confirm')}
        isLoading={isResetting}
        handleConfirm={handleConfirmReset}
      />
    </Dialog>
  )
}
