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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import {
  StaticDataTable,
  type StaticDataTableColumn,
  PageSwitcher,
} from '@/components/data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SectionPageLayout } from '@/components/layout'
import { Button } from '@/components/ui/button'
import { Skeleton } from '@/components/ui/skeleton'
import { LoginSessionsCard } from '@/features/security/components/login-sessions-card'
import { TicketCenter } from '@/features/tickets/ticket-center'
import { WalletLotProjectionLines } from '@/features/wallet/components/wallet-lot-projection'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { formatQuota } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import type { OwnerCustomer } from '@/lib/site-types'
import { useAuthStore } from '@/stores/auth-store'

import {
  getStaffCustomers,
  getStaffSelf,
  STAFF_PAGE_SIZE,
  type StaffCustomerAction,
  type StaffOrderType,
} from './api'
import { StaffCustomerActionDialog } from './customer-actions'
import { StaffRecordsDialog } from './records-dialog'
import { StaffOrdersDialog } from './staff-orders-dialog'

export function StaffWorkspace() {
  const { t } = useTranslation()
  const userId = useAuthStore((state) => state.auth.user?.id)
  const [page, setPage] = useState(1)
  const [customerAction, setCustomerAction] = useState<{
    customer: OwnerCustomer
    action: StaffCustomerAction
  } | null>(null)
  const [orders, setOrders] = useState<{
    customer: OwnerCustomer
    version: number
  } | null>(null)
  const [records, setRecords] = useState<{
    customer: OwnerCustomer
    kind: 'topups' | 'logs'
  } | null>(null)
  const self = useAuthQuery({
    queryKey: ['adty-staff', userId, 'self'],
    queryFn: getStaffSelf,
    retry: false,
    refetchInterval: (query) =>
      query.state.status === 'error' ? false : 30000,
  })
  const grants = self.data?.staff.permissions ?? []
  const canList = grants.includes('customers.read')
  const orderTypes: StaffOrderType[] = []
  if (grants.includes('customers.topups')) orderTypes.push('topup', 'voucher')
  if (grants.includes('customers.usage')) orderTypes.push('consumption')
  const list = useAuthQuery({
    queryKey: [
      'adty-staff',
      userId,
      self.data?.staff.version,
      'customers',
      page,
    ],
    queryFn: () => getStaffCustomers(page),
    enabled: self.isSuccess && canList,
    retry: false,
  })
  const columns: StaticDataTableColumn<OwnerCustomer>[] = [
    {
      id: 'user',
      header: t('ID / Username'),
      cell: (customer) => (
        <span className='tabular-nums'>
          {formatUserIdentity(customer.id, customer.username)}
        </span>
      ),
    },
    {
      id: 'email',
      header: t('Email'),
      cell: (customer) => customer.email || '—',
    },
    {
      id: 'status',
      header: t('Status'),
      cell: (customer) =>
        customer.status === 1 ? t('Enabled') : t('Disabled'),
    },
  ]
  if (grants.includes('customers.balance')) {
    columns.push({
      id: 'balance',
      header: t('Balance'),
      cell: (customer) =>
        customer.balance === undefined ? (
          '—'
        ) : (
          <div>
            <div>{formatQuota(customer.balance)}</div>
            <WalletLotProjectionLines
              compact
              projection={customer.wallet_lot_projection}
            />
          </div>
        ),
    })
  }
  if (grants.includes('customers.usage')) {
    columns.push({
      id: 'usage',
      header: t('Usage'),
      cell: (customer) =>
        customer.used_quota === undefined
          ? '—'
          : formatQuota(customer.used_quota),
    })
  }
  if (
    orderTypes.length > 0 ||
    grants.includes('customers.topups') ||
    grants.includes('customers.usage') ||
    grants.includes('customers.disable')
  ) {
    columns.push({
      id: 'actions',
      header: t('Actions'),
      cell: (customer) => (
        <div className='flex flex-wrap gap-1'>
          {orderTypes.length > 0 && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() =>
                setOrders({ customer, version: self.data?.staff.version ?? 0 })
              }
            >
              {t('Orders')}
            </Button>
          )}
          {grants.includes('customers.topups') && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => setRecords({ customer, kind: 'topups' })}
            >
              {t('Recharge records')}
            </Button>
          )}
          {grants.includes('customers.usage') && (
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={() => setRecords({ customer, kind: 'logs' })}
            >
              {t('Usage records')}
            </Button>
          )}
          {customer.status === 1 && grants.includes('customers.disable') && (
            <Button
              type='button'
              size='sm'
              variant='destructive'
              onClick={() => setCustomerAction({ customer, action: 'disable' })}
            >
              {t('Disable customer')}
            </Button>
          )}
        </div>
      ),
    })
  }
  return (
    <SectionPageLayout>
      <SectionPageLayout.Title>{t('Staff workspace')}</SectionPageLayout.Title>
      <SectionPageLayout.Content>
        {self.isPending && <Skeleton className='h-32' />}
        {self.isError && <ErrorState onRetry={() => void self.refetch()} />}
        {self.isSuccess && (
          <div className='flex flex-col gap-4'>
            <p className='tabular-nums'>
              {self.data.site_name} ·{' '}
              {formatUserIdentity(
                self.data.staff.user_id,
                self.data.staff.username
              )}
              {self.data.staff.display_name &&
              self.data.staff.display_name !== self.data.staff.username
                ? ` (${self.data.staff.display_name})`
                : ''}
            </p>
            <Button
              type='button'
              variant='outline'
              onClick={() => {
                void self.refetch()
                if (canList) void list.refetch()
              }}
            >
              {t('Refresh')}
            </Button>
            {grants.includes('tickets.manage') && (
              <TicketCenter key={self.data.staff.version} scope='staff' />
            )}
            {!canList && !grants.includes('tickets.manage') && (
              <EmptyState
                title={t('No customer permissions have been assigned.')}
              />
            )}
            {canList && list.isPending && <Skeleton className='h-32' />}
            {canList && list.isError && (
              <ErrorState onRetry={() => void list.refetch()} />
            )}
            {canList && list.isSuccess && (
              <>
                <StaticDataTable
                  data={list.data.items ?? []}
                  getRowKey={(customer) => customer.id}
                  columns={columns}
                  tableProps={{ 'aria-label': t('Customers') }}
                  emptyContent={<EmptyState title={t('No customers yet')} />}
                />
                <PageSwitcher
                  page={page}
                  total={list.data.total}
                  pageSize={STAFF_PAGE_SIZE}
                  onPageChange={setPage}
                />
              </>
            )}
            {orders &&
              canList &&
              orderTypes.length > 0 &&
              orders.version === self.data.staff.version && (
                <StaffOrdersDialog
                  key={`${userId}-${orders.version}-${orders.customer.id}`}
                  userId={userId ?? 0}
                  staffVersion={orders.version}
                  customer={orders.customer}
                  orderTypes={orderTypes}
                  onClose={() => setOrders(null)}
                />
              )}
            {records &&
              canList &&
              grants.includes(
                records.kind === 'topups'
                  ? 'customers.topups'
                  : 'customers.usage'
              ) && (
                <StaffRecordsDialog
                  key={`${self.data.staff.version}-${records.customer.id}-${records.kind}`}
                  userId={userId ?? 0}
                  staffVersion={self.data.staff.version}
                  customer={records.customer}
                  kind={records.kind}
                  onClose={() => setRecords(null)}
                />
              )}
            {customerAction &&
              canList &&
              grants.includes('customers.disable') && (
                <StaffCustomerActionDialog
                  key={`${self.data.staff.version}-${customerAction.customer.id}-${customerAction.action}`}
                  customer={customerAction.customer}
                  action={customerAction.action}
                  userId={userId ?? 0}
                  onClose={() => setCustomerAction(null)}
                />
              )}
            {/* Staff cannot change passwords or use step-up, so this card only
                offers session actions the server allows without it. */}
            <LoginSessionsCard />
          </div>
        )}
      </SectionPageLayout.Content>
    </SectionPageLayout>
  )
}
