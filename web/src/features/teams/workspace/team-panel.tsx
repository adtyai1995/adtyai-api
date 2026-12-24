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
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Card, CardContent } from '@/components/ui/card'
import { cancelAdtyOrder, getAdtyOrder } from '@/features/wallet/adty/api'
import { EpayPayDialog } from '@/features/wallet/adty/components/epay-pay-dialog'
import { UsdtPayDialog } from '@/features/wallet/adty/components/usdt-pay-dialog'
import {
  updateServerClockFromResponseHeaders,
  useNowSeconds,
} from '@/features/wallet/adty/lib/countdown'
import { detectPayDevice } from '@/features/wallet/adty/lib/device'
import type { AdtyOrderExt, AdtyPage } from '@/features/wallet/adty/types'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import {
  createServerError,
  getServerErrorMessage,
  requireServerSuccess,
} from '@/lib/server-error-message'

import { TeamBillingSection } from './team-billing-section'
import { TeamInvitesSection } from './team-invites-section'
import {
  TeamBindAndLifecycleActions,
  TeamKeysSection,
} from './team-keys-section'
import { TeamMembersSection } from './team-members-section'
import { TeamOverviewSection, TeamRenameForm } from './team-overview-section'
import { TeamTopupSection } from './team-topup-section'
import {
  buildReturnedCheckout,
  isTeamOrderExpired,
  isUsdtTeamCheckout,
  TEAM_TOPUP_PAGE_SIZE,
  type TeamActionRunner,
  type TeamMine,
  type TeamTopupRow,
} from './team-types'

type TeamPanelProps = {
  returnTradeNo?: string
  onReturnClosed?: () => void
}

export function TeamPanel(props: TeamPanelProps = {}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [dismissedReturnTradeNo, setDismissedReturnTradeNo] = useState<string>()
  const [checkout, setCheckout] = useState<AdtyOrderExt | null>(null)
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const [topupHistory, setTopupHistory] = useState<{
    teamId: number
    page: number
  }>()

  const returnTradeNo = props.returnTradeNo?.trim() || undefined
  const returning = Boolean(
    returnTradeNo && returnTradeNo !== dismissedReturnTradeNo
  )

  const mine = useAuthQuery({
    queryKey: ['adty-team', 'mine'],
    queryFn: async () => {
      const response = await api.get('/api/adty/teams/mine')
      const body = response.data as {
        success?: boolean
        data?: { team?: TeamMine | null }
      }
      if (!body.success) throw createServerError(body, t('Failed to load data'))
      return body.data?.team ?? null
    },
  })

  const team = mine.data
  const isActive = team?.status === 'active'
  const isLeader = team?.role === 'leader'

  const returnOrderQuery = useAuthQuery({
    queryKey: ['adty-team', 'return', returnTradeNo],
    enabled: returning && Boolean(team?.team_id),
    queryFn: () => getAdtyOrder(returnTradeNo ?? ''),
  })

  const pendingOrders = useAuthQuery({
    queryKey: ['adty-team', 'pending-orders', team?.team_id],
    enabled: isLeader && isActive,
    queryFn: async () => {
      const res = await api.get<{
        success: boolean
        data: { items: TeamTopupRow[] }
      }>(`/api/adty/teams/${team?.team_id}/topups`, {
        params: { status: 'pending' },
      })
      updateServerClockFromResponseHeaders(res.headers)
      return requireServerSuccess(res.data).data.items ?? []
    },
  })

  const topupPage =
    topupHistory && topupHistory.teamId === team?.team_id
      ? topupHistory.page
      : 1
  const teamTopups = useAuthQuery({
    queryKey: [
      'adty-team',
      'topup-history',
      team?.team_id,
      topupPage,
      TEAM_TOPUP_PAGE_SIZE,
    ],
    enabled: isLeader && Boolean(team?.team_id),
    queryFn: async () => {
      const res = await api.get<{
        success: boolean
        data: AdtyPage<TeamTopupRow>
      }>(`/api/adty/teams/${team?.team_id}/topups`, {
        params: { p: topupPage, page_size: TEAM_TOPUP_PAGE_SIZE },
      })
      updateServerClockFromResponseHeaders(res.headers)
      return requireServerSuccess(res.data).data
    },
  })

  const rawPendingOrders = pendingOrders.data ?? []
  const hasAnyPendingTeamTopup =
    rawPendingOrders.length > 0 ||
    (teamTopups.data?.items ?? []).some((item) => item.status === 'pending')
  const nowSec = useNowSeconds(hasAnyPendingTeamTopup)
  const activePendingOrders = rawPendingOrders.filter(
    (order) => !isTeamOrderExpired(order, nowSec)
  )
  const activePendingTradeNos = new Set(
    activePendingOrders.map((item) => item.trade_no)
  )

  const refreshTopups = useCallback(() => {
    void queryClient.invalidateQueries({
      queryKey: ['adty-team', 'pending-orders', team?.team_id],
    })
    void queryClient.invalidateQueries({
      queryKey: ['adty-team', 'topup-history', team?.team_id],
    })
  }, [queryClient, team?.team_id])
  useEffect(() => {
    if (!hasAnyPendingTeamTopup) return
    const onVisible = () => {
      if (document.visibilityState === 'visible') refreshTopups()
    }
    document.addEventListener('visibilitychange', onVisible)
    return () => document.removeEventListener('visibilitychange', onVisible)
  }, [hasAnyPendingTeamTopup, refreshTopups])

  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: ['adty-team'] })
    void queryClient.invalidateQueries({ queryKey: ['adty-topup'] })
  }

  const run: TeamActionRunner = async (action) => {
    setPending(true)
    setError('')
    try {
      await action()
      refresh()
    } catch (cause) {
      const message = getServerErrorMessage(cause, t('Failed to save'))
      setError(message)
      toast.error(message)
    } finally {
      setPending(false)
    }
  }

  const returnedOrder = returnOrderQuery.data
  const returnedMatchesTeam = Boolean(
    returnedOrder &&
    team?.team_id &&
    returnedOrder.ext?.business === 'team_topup' &&
    returnedOrder.ext?.team_id === team.team_id
  )
  const returnedCheckout: AdtyOrderExt | null =
    returning && returnedOrder && returnedMatchesTeam
      ? buildReturnedCheckout(returnedOrder)
      : null
  const activeCheckout = checkout ?? returnedCheckout
  const activeGatewayReturn = !checkout && Boolean(returnedCheckout)

  const closeCheckout = () => {
    if (activeGatewayReturn && returnTradeNo) {
      setDismissedReturnTradeNo(returnTradeNo)
      props.onReturnClosed?.()
    }
    setCheckout(null)
    refresh()
  }

  const resumeTeamOrder = (order: TeamTopupRow) => {
    if (!team || order.confirming || isTeamOrderExpired(order, nowSec)) return
    void run(async () => {
      const response = await api.post(
        `/api/adty/teams/${team.team_id}/topups/${encodeURIComponent(order.trade_no)}/resume`,
        { device: detectPayDevice() }
      )
      setCheckout(requireServerSuccess(response.data).data as AdtyOrderExt)
    })
  }

  const cancelTeamOrder = (tradeNo: string) => {
    void run(async () => {
      await cancelAdtyOrder(tradeNo)
      toast.success(t('Order canceled'))
    })
  }

  return (
    <>
      <Card>
        <CardContent className='flex flex-col gap-4 py-4'>
          <div className='flex flex-col gap-1'>
            <h2 className='text-sm font-medium'>{t('Team')}</h2>
            <p className='text-muted-foreground text-sm'>
              {t(
                'A team key spends the shared balance. The discount applies only to that key.'
              )}
            </p>
          </div>
          {returning && returnOrderQuery.isError && (
            <ErrorState onRetry={() => void returnOrderQuery.refetch()} />
          )}
          {mine.isPending && <LoadingState />}
          {mine.isError && <ErrorState onRetry={() => void mine.refetch()} />}
          {mine.isSuccess && !team && (
            <EmptyState
              title={t('You are not in a team')}
              description={t(
                'Site administrators can create teams or issue team registration links.'
              )}
            />
          )}
          {team && <TeamOverviewSection team={team} isActive={isActive} />}
          {team && isLeader && !isActive && (
            <TeamMembersSection
              team={team}
              isActive={false}
              pending={pending}
              error={error}
              onClearError={() => setError('')}
              onRun={run}
            />
          )}
          {team && isLeader && isActive && (
            <div className='flex flex-col gap-2'>
              <TeamRenameForm team={team} pending={pending} onRun={run} />
              <TeamTopupSection
                team={team}
                pending={pending}
                pendingOrdersError={pendingOrders.isError}
                onRetryPendingOrders={refreshTopups}
                activePendingOrders={activePendingOrders}
                onRun={run}
                onCheckoutCreated={(order) => {
                  setTopupHistory(undefined)
                  setCheckout(order)
                }}
                onResumeOrder={resumeTeamOrder}
                onCancelOrder={cancelTeamOrder}
              />
              <TeamInvitesSection
                team={team}
                pending={pending}
                onPendingChange={setPending}
                onErrorChange={setError}
                onRun={run}
              />
              <TeamMembersSection
                team={team}
                isActive
                pending={pending}
                error={error}
                onClearError={() => setError('')}
                onRun={run}
              />
              <TeamBindAndLifecycleActions
                team={team}
                pending={pending}
                error={error}
                onClearError={() => setError('')}
                onRun={run}
              />
            </div>
          )}
          {team && !isLeader && isActive && (
            <TeamBindAndLifecycleActions
              team={team}
              pending={pending}
              error={error}
              onClearError={() => setError('')}
              onRun={run}
            />
          )}
          {team && (
            <TeamKeysSection
              team={team}
              isActive={isActive}
              pending={pending}
              onRun={run}
            />
          )}
          {team && isLeader && (
            <TeamBillingSection
              teamId={team.team_id}
              isActive={isActive}
              pending={pending}
              teamTopups={teamTopups.data}
              onTopupPageChange={(page) =>
                setTopupHistory({ teamId: team.team_id, page })
              }
              teamTopupsLoading={teamTopups.isLoading}
              teamTopupsError={teamTopups.isError}
              onRetryTeamTopups={refreshTopups}
              activePendingTradeNos={activePendingTradeNos}
              nowSec={nowSec}
              onResumeOrder={resumeTeamOrder}
              onCancelOrder={cancelTeamOrder}
            />
          )}
          {error && (
            <p role='alert' className='text-destructive text-sm'>
              {error}
            </p>
          )}
        </CardContent>
      </Card>
      {activeCheckout &&
        (isUsdtTeamCheckout(activeCheckout) ? (
          <UsdtPayDialog
            key={activeCheckout.trade_no}
            tradeNo={activeCheckout.trade_no}
            chain={activeCheckout.method}
            amount={Number(activeCheckout.face_usd)}
            onClose={closeCheckout}
            onChangeChain={closeCheckout}
            onSettled={refresh}
          />
        ) : (
          <EpayPayDialog
            key={activeCheckout.trade_no}
            tradeNo={activeCheckout.trade_no}
            method={activeCheckout.method}
            amount={Number(activeCheckout.face_usd)}
            gatewayReturn={activeGatewayReturn}
            onClose={closeCheckout}
            onSettled={refresh}
          />
        ))}
    </>
  )
}
