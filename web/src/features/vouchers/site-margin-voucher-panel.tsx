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
  keepPreviousData,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query'
import { useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { SITE_ADMIN_ROOT_KEY } from '@/lib/adty-query-keys'
import { api } from '@/lib/api'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { requireServerSuccess } from '@/lib/server-error-message'
import {
  parseSiteBrand,
  type SitePage,
  type SitePickerSummary,
} from '@/lib/site-types'

import {
  adtyVoucherKeys,
  cancelAdminVoucherById,
  freezeAdminVoucherById,
  getAdminVouchersList,
  issueAdminVoucherBatch,
} from './api'
import { VoucherBatchFields } from './components/voucher-batch-fields'
import { VoucherListSection } from './components/voucher-list-section'
import { VoucherReconcileBanner } from './components/voucher-reconcile-banner'
import { useVoucherBatchController } from './hooks/use-voucher-batch-controller'
import { VoucherBatchResultDialog } from './voucher-batch-result-dialog'

const PAGE_SIZE = 20
const SITES_PAGE_SIZE = 100
const MAX_SITES_PAGES = 50

async function fetchSitesPage(params: {
  p: number
  page_size: number
}): Promise<SitePage<SitePickerSummary>> {
  const res = await api.get<{
    success: boolean
    message?: string
    data: SitePage<SitePickerSummary>
  }>('/api/adty/admin/sites', { params })
  return requireServerSuccess(res.data).data
}

async function fetchAllSitesForMarginVouchers(
  loadPage: (params: {
    p: number
    page_size: number
  }) => Promise<SitePage<SitePickerSummary>>
): Promise<SitePickerSummary[]> {
  const collected: SitePickerSummary[] = []
  const seen = new Set<number>()
  for (let currentPage = 1; currentPage <= MAX_SITES_PAGES; currentPage += 1) {
    const res = await loadPage({ p: currentPage, page_size: SITES_PAGE_SIZE })
    const batch = Array.isArray(res?.items) ? res.items : []
    for (const site of batch) {
      if (!seen.has(site.id)) {
        seen.add(site.id)
        collected.push(site)
      }
    }
    const total = Number(res?.total) || 0
    if (
      batch.length < SITES_PAGE_SIZE ||
      (total > 0 && collected.length >= total)
    ) {
      break
    }
  }
  return collected
}

function formatSiteOptionLabel(site: SitePickerSummary): string {
  const brand = parseSiteBrand(site.brand)
  const host = site.host || `${site.subdomain}.${site.root_domain}`
  const owner = formatUserIdentity(site.owner_user_id, site.owner_username)
  if (brand.name) {
    return `${brand.name} · ${host} (${owner})`
  }
  return `${host} (${owner})`
}

/**
 * Dedicated Root panel for subsite margin recharge codes (`purpose = 'site_margin'`).
 * Embedded inside `/site-admin/vouchers` so margin codes are completely separated
 * from main-site user redemption codes.
 */
export function SiteMarginVoucherPanel(
  props: {
    fetchSitesPage?: (params: {
      p: number
      page_size: number
    }) => Promise<SitePage<SitePickerSummary>>
  } = {}
) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const batch = useVoucherBatchController({ intentPrefix: 'vch-batch' })

  const [selectedSiteId, setSelectedSiteId] = useState('')
  const [filterSiteId, setFilterSiteId] = useState('')
  const [statusFilter, setStatusFilter] = useState('')
  const [batchNoFilter, setBatchNoFilter] = useState('')
  const [page, setPage] = useState(1)

  const sitesQuery = useAuthQuery({
    queryKey: [
      ...SITE_ADMIN_ROOT_KEY,
      'sites-for-margin-vouchers',
      { page_size: SITES_PAGE_SIZE },
    ],
    queryFn: () =>
      fetchAllSitesForMarginVouchers(props.fetchSitesPage ?? fetchSitesPage),
  })

  const allSites = useMemo(
    () => (Array.isArray(sitesQuery.data) ? sitesQuery.data : []),
    [sitesQuery.data]
  )
  const activeSites = useMemo(
    () => allSites.filter((site) => site.status === 'active'),
    [allSites]
  )
  const siteLookup = useMemo(() => {
    const map = new Map<number, SitePickerSummary>()
    for (const site of allSites) {
      map.set(site.id, site)
    }
    return map
  }, [allSites])

  const targetSiteNumericId = Number(selectedSiteId) || 0
  const selectedSite = siteLookup.get(targetSiteNumericId)

  const list = useAuthQuery({
    queryKey: adtyVoucherKeys.adminList({
      purpose: 'site_margin',
      site_id: Number(filterSiteId) || 0,
      status: statusFilter,
      batch_no: batchNoFilter.trim(),
      page,
    }),
    queryFn: () =>
      getAdminVouchersList({
        purpose: 'site_margin',
        site_id: Number(filterSiteId) || undefined,
        status: statusFilter,
        batch_no: batchNoFilter.trim(),
        page,
        page_size: PAGE_SIZE,
      }),
    placeholderData: keepPreviousData,
  })

  const refresh = () => {
    void client.invalidateQueries({ queryKey: adtyVoucherKeys.all })
    void client.invalidateQueries({ queryKey: SITE_ADMIN_ROOT_KEY })
    void invalidateSidebarBadges(client)
  }

  const issue = useMutation({
    mutationFn: async (input: {
      siteId: number
      amountUsd: string
      count: number
      reason: string
      intentKey: string
      targetSiteLabel: string
    }) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.voucher.issue',
        context: {
          action: 'issue',
          purpose: 'site_margin',
          amount_usd: input.amountUsd,
          count: input.count,
          ...(input.siteId > 0 ? { site_id: input.siteId } : {}),
        },
        title: t('Confirm it is you'),
        description: t(
          'Issuing margin recharge codes requires fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      return issueAdminVoucherBatch(
        {
          purpose: 'site_margin',
          site_id: input.siteId,
          amount_usd: input.amountUsd,
          count: input.count,
          reason: input.reason,
          intent_key: input.intentKey,
        },
        proof.proof_token
      )
    },
    onSuccess: (issued, input) => {
      if (!issued) return
      const outcome = batch.handleBatchIssued(issued, {
        fallbackReason: input.reason,
        requestedCount: input.count,
        targetSiteLabel: input.targetSiteLabel,
      })
      if (outcome.kind === 'issued') {
        toast.success(
          t('Issued {{count}} margin recharge code(s)', {
            count: outcome.batch.count,
          })
        )
      }
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  const change = useMutation({
    mutationFn: async (input: { kind: 'freeze' | 'cancel'; id: number }) => {
      const proof = await verification.requestVerification({
        scope: 'adty.admin.voucher.issue',
        context: { action: input.kind, voucher_id: input.id },
        title: t('Confirm it is you'),
        description:
          input.kind === 'freeze'
            ? t(
                'Freezing a margin recharge code requires a fresh verification.'
              )
            : t(
                'Cancelling a margin recharge code requires a fresh verification.'
              ),
      })
      if (!proof?.proof_token) return false
      if (input.kind === 'freeze') {
        await freezeAdminVoucherById(input.id, proof.proof_token)
      } else {
        await cancelAdminVoucherById(input.id, proof.proof_token)
      }
      return true
    },
    onSuccess: (changed, input) => {
      if (!changed) return
      if (input.kind === 'cancel') {
        batch.clearIfReconciledId(input.id)
      }
      toast.success(
        input.kind === 'freeze' ? t('Code frozen') : t('Code cancelled')
      )
      refresh()
    },
    onError: (error) => handleServerError(error),
  })

  return (
    <div className='flex flex-col gap-8'>
      <SettingsSection
        title={t('Issue site margin recharge codes')}
        description={t(
          'Only the target active site owner can redeem these codes to credit their site margin wallet. Generate 1 to 100 codes per batch; plaintext codes are shown once.'
        )}
      >
        {sitesQuery.isError && (
          <ErrorState onRetry={() => void sitesQuery.refetch()} />
        )}
        <form
          className='flex max-w-xl flex-col gap-4'
          onSubmit={(event) => {
            event.preventDefault()
            const trimmedAmount = batch.amount.trim()
            const trimmedReason = batch.reason.trim()
            if (
              issue.isPending ||
              batch.reconciled !== null ||
              targetSiteNumericId <= 0 ||
              !batch.summary.valid ||
              trimmedReason === ''
            ) {
              return
            }
            const intentKey = batch.resolveIntentKey(
              `site_margin:${targetSiteNumericId}:${trimmedAmount}:${batch.summary.count}:${trimmedReason}`
            )
            issue.mutate({
              siteId: targetSiteNumericId,
              amountUsd: trimmedAmount,
              count: batch.summary.count,
              reason: trimmedReason,
              intentKey,
              targetSiteLabel: selectedSite
                ? formatSiteOptionLabel(selectedSite)
                : `#${targetSiteNumericId}`,
            })
          }}
        >
          <div className='flex max-w-lg flex-col gap-1.5'>
            <Label htmlFor='margin-voucher-site'>{t('Target site')}</Label>
            <NativeSelect
              id='margin-voucher-site'
              className='w-full'
              value={selectedSiteId}
              disabled={sitesQuery.isPending}
              onChange={(event) => {
                setSelectedSiteId(event.target.value)
                batch.clearReconciled()
              }}
            >
              <NativeSelectOption value=''>
                {sitesQuery.isPending
                  ? t('Loading...')
                  : t('Select an active site')}
              </NativeSelectOption>
              {activeSites.map((site) => (
                <NativeSelectOption key={site.id} value={String(site.id)}>
                  {formatSiteOptionLabel(site)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
          </div>

          <VoucherBatchFields
            idPrefix='margin-voucher'
            amount={batch.amount}
            count={batch.countRaw}
            reason={batch.reason}
            summary={batch.summary}
            amountPlaceholder='100.00'
            reasonPlaceholder={t('e.g. Offline bank transfer margin deposit')}
            maxWidthClassName='max-w-lg'
            onAmountChange={batch.setAmount}
            onCountChange={batch.setCountRaw}
            onReasonChange={batch.setReason}
          />

          <div className='flex flex-wrap items-center gap-2'>
            <Button
              type='submit'
              variant='brand'
              disabled={
                issue.isPending ||
                batch.reconciled !== null ||
                targetSiteNumericId <= 0 ||
                !batch.summary.valid ||
                batch.reason.trim() === ''
              }
            >
              {batch.summary.count > 1
                ? t('Issue {{count}} margin codes', {
                    count: batch.summary.count,
                  })
                : t('Issue margin recharge code')}
            </Button>
            {batch.batchResult && (
              <Button
                type='button'
                variant='outline'
                onClick={() => batch.setResultOpen(true)}
              >
                {t('View last generated codes')}
              </Button>
            )}
          </div>

          {batch.reconciled && (
            <VoucherReconcileBanner
              reconciled={batch.reconciled}
              testId='margin-voucher-reconcile-banner'
              cancelPending={change.isPending}
              onFilterBatch={(batchNo) => {
                setBatchNoFilter(batchNo)
                setPage(1)
              }}
              onCancelSingle={(id) => change.mutate({ kind: 'cancel', id })}
              onPrepareReplacement={batch.prepareReplacement}
            />
          )}
        </form>
      </SettingsSection>

      <VoucherListSection
        title={t('Margin recharge codes')}
        description={t('Showing only subsite margin recharge codes.')}
        rows={list.data?.items ?? []}
        total={Number(list.data?.total) || 0}
        page={page}
        pageSize={PAGE_SIZE}
        isPending={list.isPending}
        isFetching={list.isFetching}
        isError={list.isError}
        busy={change.isPending}
        batchNoFilter={batchNoFilter}
        statusFilter={statusFilter}
        showTargetSite
        formatTargetSite={(siteId) => {
          const found = siteLookup.get(siteId)
          return found ? formatSiteOptionLabel(found) : `#${siteId}`
        }}
        extraFilters={
          <NativeSelect
            className='max-w-52'
            aria-label={t('Filter by site')}
            value={filterSiteId}
            onChange={(event) => {
              setFilterSiteId(event.target.value)
              setPage(1)
            }}
          >
            <NativeSelectOption value=''>{t('All sites')}</NativeSelectOption>
            {allSites.map((site) => (
              <NativeSelectOption key={site.id} value={String(site.id)}>
                {formatSiteOptionLabel(site)}
              </NativeSelectOption>
            ))}
          </NativeSelect>
        }
        onBatchNoFilterChange={setBatchNoFilter}
        onStatusFilterChange={setStatusFilter}
        onPageChange={setPage}
        onRefetch={() => void list.refetch()}
        onFreeze={(voucher) =>
          change.mutate({ kind: 'freeze', id: voucher.id })
        }
        onCancel={(voucher) =>
          change.mutate({ kind: 'cancel', id: voucher.id })
        }
      />

      <VoucherBatchResultDialog
        batch={batch.batchResult}
        open={batch.resultOpen && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && verification.isActive) return
          batch.setResultOpen(nextOpen)
        }}
      />

      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
