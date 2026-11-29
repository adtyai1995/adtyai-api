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
import { keepPreviousData } from '@tanstack/react-query'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ReferralAuditTable } from '@/features/referral/shared/referral-audit-table'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { OWNER_PAGE_SIZE, siteOwnerKeys } from '@/lib/adty-query-keys'

import { getOwnerSiteReferralAuditLogs } from './api'
import { siteAuditActionLabel } from './site-referral-helpers'

export function SiteAuditLogTab() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-referral-audit-logs', { page }),
    queryFn: () => getOwnerSiteReferralAuditLogs(page, OWNER_PAGE_SIZE),
    placeholderData: keepPreviousData,
  })
  const rows = (Array.isArray(query.data?.items) ? query.data.items : []).map(
    (row) => ({
      id: row.id,
      created_at: row.created_at,
      action: row.action,
      operatorId: row.operator_id,
      operatorUsername: row.operator_username,
      targetUserId: row.target_user_id,
      targetUsername: row.target_username,
      reason: row.reason,
      old_value: row.old_value,
      new_value: row.new_value,
      ip: row.ip,
    })
  )

  return (
    <section className='flex flex-col gap-3 pt-4'>
      <p className='text-muted-foreground max-w-2xl text-sm'>
        {t(
          'Records of withdrawal reviews, affiliate adjustments, invite bindings, and referral settings changes on this site.'
        )}
      </p>
      <ReferralAuditTable
        rows={rows}
        total={Number(query.data?.total) || 0}
        page={page}
        pageSize={OWNER_PAGE_SIZE}
        isPending={query.isPending && !query.data}
        isError={query.isError}
        onRetry={() => void query.refetch()}
        onPageChange={setPage}
        formatAction={(action) => siteAuditActionLabel(t, action)}
      />
    </section>
  )
}
