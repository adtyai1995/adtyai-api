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

import { ContentSection } from '@/components/layout'
import { ReferralAuditTable } from '@/features/referral/shared/referral-audit-table'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { referralAuditActionLabel } from '@/lib/audit-labels'

import {
  ADMIN_REFERRAL_PAGE_SIZE,
  adminReferralKeys,
  getReferralAuditLogs,
} from '../api'

/** Referral admin actions: withdrawal reviews, affiliate changes, rate changes. */
export function AuditLogPanel() {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const query = useAuthQuery({
    queryKey: adminReferralKeys.list('audit-logs', { page }),
    queryFn: () => getReferralAuditLogs({ p: page }),
    placeholderData: keepPreviousData,
  })
  const rows = (Array.isArray(query.data?.items) ? query.data.items : []).map(
    (row) => ({
      id: row.id,
      created_at: row.created_at,
      action: row.action,
      operatorId: row.admin_user_id,
      operatorUsername: row.admin_username,
      targetUserId: row.target_user_id,
      targetUsername: row.target_username,
      reason: row.reason,
      old_value: row.old_value,
      new_value: row.new_value,
      ip: row.ip,
    })
  )

  return (
    <ContentSection
      title={t('Admin activity')}
      description={t(
        'Who reviewed withdrawals, changed affiliates, adjusted commission or changed the withdrawal rate.'
      )}
    >
      <ReferralAuditTable
        rows={rows}
        total={Number(query.data?.total) || 0}
        page={page}
        pageSize={ADMIN_REFERRAL_PAGE_SIZE}
        isPending={query.isPending}
        isError={query.isError}
        onRetry={() => void query.refetch()}
        onPageChange={setPage}
        formatAction={(action) => referralAuditActionLabel(t, action)}
      />
    </ContentSection>
  )
}
