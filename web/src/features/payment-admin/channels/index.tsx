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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { Plus } from 'lucide-react'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { SectionPageLayout } from '@/components/layout/components/section-page-layout'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { PAYMENT_SCENES_QUERY_KEY } from '@/lib/adty-query-keys'
import { handleServerError } from '@/lib/handle-server-error'
import { sceneBusinessLabels } from '@/lib/payment-scene-labels'
import { ROLE } from '@/lib/roles'
import type { EpayChannelStatusValue } from '@/lib/secure-verification-types'
import { useAuthStore } from '@/stores/auth-store'

import {
  deleteEpayChannel,
  epayChannelsQueryKey,
  getEpayChannels,
  revokeEpayChannel,
  setEpayChannelStatus,
  testEpayChannel,
  type EpayChannel,
} from './api'
import { ChannelDrawer } from './components/channel-drawer'
import { ReplaceChannelDrawer } from './components/replace-channel-drawer'

const STATUS_VARIANT = {
  enabled: 'success',
  maintenance: 'warning',
  disabled: 'neutral',
  revoked: 'danger',
} as const

function paymentMethodLabel(
  method: string,
  t: (key: string) => string
): string {
  if (method === 'alipay') return t('Alipay')
  if (method === 'wxpay') return t('WeChat Pay')
  return method
}

function paymentReturnTypeLabel(
  returnType: string,
  t: (key: string) => string
): string {
  switch (returnType) {
    case 'qrcode':
      return t('QR code')
    case 'payurl':
      return t('Payment URL')
    case 'urlscheme':
      return t('App scheme')
    default:
      return returnType
  }
}

function paymentOrderModeLabel(
  orderMode: string,
  t: (key: string) => string
): string {
  if (orderMode === 'api') return t('API order')
  if (orderMode === 'submit') return t('Form submit')
  return orderMode
}

function paymentChannelStatusLabel(
  status: EpayChannel['status'],
  t: (key: string) => string
): string {
  switch (status) {
    case 'enabled':
      return t('Enabled')
    case 'maintenance':
      return t('Maintenance')
    case 'disabled':
      return t('Disabled')
    case 'revoked':
      return t('Revoked')
    default:
      return status
  }
}

function paymentStatusReasonLabel(
  reason: string,
  t: (key: string) => string
): string {
  switch (reason) {
    case 'manual':
      return t('Manual')
    case 'unpaid':
      return t('Consecutive unpaid orders')
    case 'probe':
      return t('Health probe failed')
    default:
      return reason
  }
}

/** Alipay / WeChat channels: status, limits, today's amount, tests and switches. */
export function PaymentChannels(props: { embedded?: boolean } = {}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const user = useAuthStore((state) => state.auth.user)
  const isRoot = user?.role === ROLE.SUPER_ADMIN
  const canOperate = canAdmin(user, ADTY_PERMISSIONS.PAYMENT_OPERATE)
  const canRead =
    isRoot || canOperate || canAdmin(user, ADTY_PERMISSIONS.PAYMENT_READ)
  const [drawerOpen, setDrawerOpen] = useState(false)
  const [editing, setEditing] = useState<EpayChannel | null>(null)
  const [replacing, setReplacing] = useState<EpayChannel | null>(null)
  const [deleting, setDeleting] = useState<EpayChannel | null>(null)
  const [revoking, setRevoking] = useState<EpayChannel | null>(null)
  const query = useAuthQuery({
    queryKey: epayChannelsQueryKey,
    queryFn: getEpayChannels,
    enabled: canRead,
  })
  const refresh = () => {
    void queryClient.invalidateQueries({ queryKey: epayChannelsQueryKey })
    void queryClient.invalidateQueries({ queryKey: PAYMENT_SCENES_QUERY_KEY })
  }

  const status = useMutation({
    mutationFn: async (args: {
      id: number
      status: EpayChannelStatusValue
    }): Promise<{ cancelled: boolean }> => {
      if (
        !canAdmin(
          useAuthStore.getState().auth.user,
          ADTY_PERMISSIONS.PAYMENT_OPERATE
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.epay.channel.status',
        context: { channel_id: args.id, status: args.status },
        title: t('Confirm it is you'),
        description: t(
          'Changing payment channels requires fresh verification.'
        ),
      })
      if (!proof?.proof_token) return { cancelled: true }
      await setEpayChannelStatus(args.id, args.status, proof.proof_token)
      return { cancelled: false }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      void refresh()
    },
    onError: (error) => handleServerError(error),
  })
  const test = useMutation({
    mutationFn: (id: number) => {
      if (
        !canAdmin(
          useAuthStore.getState().auth.user,
          ADTY_PERMISSIONS.PAYMENT_OPERATE
        )
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      return testEpayChannel(id)
    },
    onSuccess: (results) => {
      if (results.length === 0) {
        toast.info(t('No enabled payment methods to test on this channel'))
      }
      for (const result of results) {
        const label = paymentMethodLabel(result.method, t)
        if (result.ok) {
          toast.success(
            t('{{method}}: returns {{type}}', {
              method: label,
              type: paymentReturnTypeLabel(result.return_type, t),
            })
          )
          continue
        }
        if (result.disabled) {
          toast.warning(
            t('{{method}} is not open on this channel and was turned off', {
              method: label,
            })
          )
          continue
        }
        toast.error(`${label}: ${result.message}`)
      }
      void refresh()
    },
    onError: (error) => handleServerError(error),
  })
  const remove = useMutation({
    mutationFn: async (id: number) => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.epay.channel.write',
        context: { channel_id: id, action: 'delete' },
        title: t('Confirm it is you'),
        description: t(
          'Changing payment channels requires fresh verification.'
        ),
      })
      if (!proof?.proof_token) return { cancelled: true as const, data: null }
      const data = await deleteEpayChannel(id, proof.proof_token)
      return { cancelled: false as const, data }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      const res = outcome.data
      setDeleting(null)
      if (res && res.disabled_scenes > 0) {
        toast.success(
          t(
            'Payment channel deleted. {{updated}} payment scenes were updated and {{disabled}} scenes with no remaining payment methods were disabled.',
            {
              updated: res.updated_scenes,
              disabled: res.disabled_scenes,
            }
          )
        )
      } else if (res && res.updated_scenes > 0) {
        toast.success(
          t('Payment channel deleted and {{updated}} payment scenes updated.', {
            updated: res.updated_scenes,
          })
        )
      } else {
        toast.success(t('Payment channel deleted'))
      }
      refresh()
    },
    onError: (error) => handleServerError(error),
  })
  const revoke = useMutation({
    mutationFn: async (id: number): Promise<{ cancelled: boolean }> => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.epay.channel.write',
        context: { channel_id: id, action: 'revoke' },
        title: t('Confirm it is you'),
        description: t(
          'Changing payment channels requires fresh verification.'
        ),
      })
      if (!proof?.proof_token) return { cancelled: true }
      await revokeEpayChannel(id, proof.proof_token)
      return { cancelled: false }
    },
    onSuccess: (outcome) => {
      if (outcome.cancelled) return
      setRevoking(null)
      void refresh()
    },
    onError: (error) => handleServerError(error),
  })

  if (!canRead) return null

  const addChannelButton = isRoot ? (
    <Button
      type='button'
      size='sm'
      variant='brand'
      onClick={() => {
        setEditing(null)
        setDrawerOpen(true)
      }}
    >
      <Plus className='size-4' aria-hidden='true' />
      {t('Add payment channel')}
    </Button>
  ) : null

  let tableContent: ReactNode
  if (query.isLoading) {
    tableContent = (
      <div className='text-muted-foreground flex min-h-32 items-center justify-center text-sm'>
        {t('Loading payment channels...')}
      </div>
    )
  } else if (query.isError) {
    tableContent = (
      <ErrorState
        className='min-h-32'
        title={t('Failed to load payment channels')}
        onRetry={() => void query.refetch()}
      />
    )
  } else {
    tableContent = (
      <StaticDataTable
        tableClassName='min-w-[820px] text-[13px] [&_td]:px-2 [&_th]:px-2'
        tableProps={{ 'aria-label': t('Payment channels') }}
        data={query.data ?? []}
        getRowKey={(row) => String(row.id)}
        emptyContent={
          <EmptyState
            className='min-h-32'
            title={t('No payment channels yet')}
          />
        }
        columns={[
          {
            id: 'name',
            header: t('Name'),
            cellClassName: 'font-medium',
            cell: (row) => row.name,
          },
          {
            id: 'sign_type',
            header: t('Signature type'),
            cell: (row) => {
              const signType = row.sign_type === 'RSA' ? 'RSA' : 'MD5'
              return (
                <StatusBadge
                  label={signType}
                  variant={signType === 'RSA' ? 'info' : 'neutral'}
                  copyable={false}
                />
              )
            },
          },
          {
            id: 'methods',
            header: t('Methods'),
            cellClassName: 'whitespace-normal',
            cell: (row) => {
              const enabledMethods = row.methods.filter((m) => m.enabled)
              if (enabledMethods.length === 0) return '-'
              return (
                <div className='flex flex-col gap-0.5 text-xs leading-snug'>
                  {enabledMethods.map((m) => (
                    <span key={m.method} className='whitespace-nowrap'>
                      {paymentMethodLabel(m.method, t)}
                      {m.return_type
                        ? ` (${paymentReturnTypeLabel(m.return_type, t)})`
                        : ''}
                    </span>
                  ))}
                </div>
              )
            },
          },
          {
            id: 'priority',
            header: t('Priority / weight'),
            cellClassName: 'tabular-nums',
            cell: (row) => `${row.priority} / ${row.weight}`,
          },
          {
            id: 'mode',
            header: t('Order mode'),
            cell: (row) => paymentOrderModeLabel(row.order_mode, t),
          },
          {
            id: 'status',
            header: t('Status'),
            cellClassName: 'whitespace-normal',
            cell: (row) => (
              <div className='flex flex-col gap-0.5'>
                <StatusBadge
                  label={paymentChannelStatusLabel(row.status, t)}
                  variant={STATUS_VARIANT[row.status]}
                  copyable={false}
                />
                {row.credential_decrypt_error && (
                  <StatusBadge
                    label={t('Credential decryption failed')}
                    variant='danger'
                    copyable={false}
                  />
                )}
                {row.status_reason && (
                  <span className='text-muted-foreground max-w-[120px] text-[11px] leading-tight'>
                    {paymentStatusReasonLabel(row.status_reason, t)}
                  </span>
                )}
              </div>
            ),
          },
          {
            id: 'unpaid',
            header: t('Unpaid in a row'),
            cellClassName: 'tabular-nums',
            cell: (row) => row.unpaid_streak,
          },
          {
            id: 'today',
            header: t('Today'),
            cellClassName: 'whitespace-normal tabular-nums',
            cell: (row) => {
              const entries = Object.entries(row.today_cny)
              if (entries.length === 0) return '-'
              return (
                <div className='flex flex-col gap-0.5 text-xs leading-snug'>
                  {entries.map(([method, sum]) => (
                    <span key={method} className='whitespace-nowrap'>
                      {paymentMethodLabel(method, t)} ¥{sum}
                    </span>
                  ))}
                </div>
              )
            },
          },
          {
            id: 'actions',
            header: t('Actions'),
            className: 'text-right',
            cellClassName: 'text-right',
            cell: (row) => (
              <div className='flex items-center justify-end gap-1 whitespace-nowrap'>
                {canOperate &&
                  row.status !== 'revoked' &&
                  (row.order_mode === 'api' || row.order_mode === 'submit') && (
                    <Button
                      size='sm'
                      variant='outline'
                      className='h-7 px-2 text-xs'
                      disabled={test.isPending}
                      onClick={() => test.mutate(row.id)}
                    >
                      {t('Test order')}
                    </Button>
                  )}
                {canOperate && row.status !== 'revoked' && (
                  <Button
                    size='sm'
                    variant='outline'
                    className='h-7 px-2 text-xs'
                    disabled={status.isPending}
                    onClick={() =>
                      status.mutate({
                        id: row.id,
                        status:
                          row.status === 'enabled' ? 'disabled' : 'enabled',
                      })
                    }
                  >
                    {row.status === 'enabled' ? t('Disable') : t('Enable')}
                  </Button>
                )}
                {isRoot && (
                  <>
                    <Button
                      size='sm'
                      variant='ghost'
                      className='h-7 px-2 text-xs'
                      onClick={() => {
                        setEditing(row)
                        setDrawerOpen(true)
                      }}
                    >
                      {t('Edit')}
                    </Button>
                    <Button
                      size='sm'
                      variant='ghost'
                      className='h-7 px-2 text-xs'
                      onClick={() => setReplacing(row)}
                    >
                      {t('Replace')}
                    </Button>
                    {row.status !== 'revoked' && (
                      <Button
                        size='sm'
                        variant='ghost'
                        className='h-7 px-2 text-xs'
                        disabled={revoke.isPending}
                        onClick={() => setRevoking(row)}
                      >
                        {t('Revoke credentials')}
                      </Button>
                    )}
                    <Button
                      size='sm'
                      variant='ghost'
                      className='h-7 px-2 text-xs'
                      onClick={() => setDeleting(row)}
                    >
                      {t('Delete')}
                    </Button>
                  </>
                )}
              </div>
            ),
          },
        ]}
      />
    )
  }

  const deleteDesc = (() => {
    if (!deleting) return ''
    const hasOrders = (deleting.order_count ?? 0) > 0
    const sceneNames = (deleting.scene_names ?? [])
      .map((name) => {
        const trimmed = name.trim()
        return trimmed ? t(sceneBusinessLabels[trimmed] || trimmed) : ''
      })
      .filter(Boolean)
    if (hasOrders && sceneNames.length > 0) {
      return t(
        'Delete {{name}}? It has {{count}} historical orders and is referenced by payment scenes ({{scenes}}). Historical orders will keep the channel name snapshot, unpaid orders will stop automatic callbacks and queries, and referencing scenes will be updated safely. Use Replace if you want to migrate scenes to another channel.',
        {
          name: deleting.name,
          count: deleting.order_count ?? 0,
          scenes: sceneNames.join(', '),
        }
      )
    }
    if (hasOrders) {
      return t(
        'Delete {{name}}? It has {{count}} historical orders. Historical orders will keep the channel name snapshot, and unpaid orders on this channel will stop automatic callbacks and queries.',
        {
          name: deleting.name,
          count: deleting.order_count ?? 0,
        }
      )
    }
    if (sceneNames.length > 0) {
      return t(
        'Delete {{name}}? Referencing payment scenes ({{scenes}}) will be updated automatically. Use Replace if you want to switch them to another channel.',
        {
          name: deleting.name,
          scenes: sceneNames.join(', '),
        }
      )
    }
    return t(
      'Delete {{name}}? This removes the payment channel configuration immediately.',
      { name: deleting.name }
    )
  })()

  const dialogs = (
    <>
      {isRoot && (
        <>
          <ChannelDrawer
            open={drawerOpen}
            channel={editing}
            onOpenChange={setDrawerOpen}
            onSaved={refresh}
          />
          <ReplaceChannelDrawer
            open={replacing !== null}
            channel={replacing}
            channels={query.data ?? []}
            onOpenChange={(open) => !open && setReplacing(null)}
            onReplaced={refresh}
          />
        </>
      )}
      <ConfirmDialog
        open={revoking !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && (verification.isActive || revoke.isPending)) return
          if (!open) setRevoking(null)
        }}
        title={t('Revoke credentials')}
        desc={t(
          'Revoke credentials for {{name}}? This clears its existing keys and blocks automatic callbacks and queries for existing orders. Reconcile old payments manually with evidence. To use this channel again, configure valid credentials in Edit to restore it to disabled status.',
          { name: revoking?.name ?? '' }
        )}
        destructive
        isLoading={revoke.isPending}
        handleConfirm={() => revoking && revoke.mutate(revoking.id)}
      />
      <ConfirmDialog
        open={deleting !== null && !verification.isActive}
        onOpenChange={(open) => {
          if (!open && (verification.isActive || remove.isPending)) return
          if (!open) setDeleting(null)
        }}
        title={t('Delete payment channel')}
        desc={deleteDesc}
        destructive
        isLoading={remove.isPending}
        handleConfirm={() => deleting && remove.mutate(deleting.id)}
      />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )

  if (props.embedded) {
    return (
      <>
        <ContentSection
          title={t('Payment channels')}
          description={t(
            'Configure one or more Epay gateways (gateway URL, merchant ID, merchant key, Alipay/WeChat method settings, limits, priority and order tests).'
          )}
          actions={addChannelButton}
        >
          {tableContent}
        </ContentSection>
        {dialogs}
      </>
    )
  }

  return (
    <>
      <SectionPageLayout>
        <SectionPageLayout.Title>
          {t('Payment channels')}
        </SectionPageLayout.Title>
        <SectionPageLayout.Description>
          {t(
            'Configure one or more Epay gateways (gateway URL, merchant ID, merchant key, Alipay/WeChat method settings, limits, priority and order tests).'
          )}
        </SectionPageLayout.Description>
        {addChannelButton && (
          <SectionPageLayout.Actions>
            {addChannelButton}
          </SectionPageLayout.Actions>
        )}
        <SectionPageLayout.Content>{tableContent}</SectionPageLayout.Content>
      </SectionPageLayout>
      {dialogs}
    </>
  )
}
