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

/** Shared referral/promotion audit action labels across platform admin and subsite owner views. */
export function referralAuditActionLabel(t: TFunction, action: string): string {
  switch (action) {
    case 'settings_update':
      return t('Updated referral settings')
    case 'partner_approve':
      return t('Approved partner application')
    case 'partner_reject':
      return t('Rejected partner application')
    case 'coverage_resume':
      return t('Resumed pending commission coverage')
    case 'commission_risk_release':
      return t('Released risk-held commission')
    case 'commission_risk_void':
      return t('Voided risk-held commission')
    case 'invite_bind':
      return t('Bound invite manually')
    case 'withdrawal_approve':
      return t('Approved withdrawal')
    case 'withdrawal_reject':
      return t('Rejected withdrawal')
    case 'withdrawal_pay':
      return t('Marked withdrawal paid')
    case 'withdrawal_fail':
      return t('Recorded failed withdrawal')
    case 'site_invite_withdrawal_approve':
      return t('Approved closed-site withdrawal')
    case 'site_invite_withdrawal_reject':
      return t('Rejected closed-site withdrawal')
    case 'site_invite_withdrawal_pay':
      return t('Marked closed-site withdrawal paid')
    case 'site_invite_withdrawal_fail':
      return t('Recorded failed closed-site withdrawal')
    case 'withdraw_cny_rate':
      return t('Changed withdrawal CNY rate')
    case 'rate':
      return t('Changed affiliate rate')
    case 'disable':
      return t('Disabled affiliate')
    case 'restore':
      return t('Restored affiliate')
    case 'freeze_settlement':
      return t('Froze settlement')
    case 'restore_settlement':
      return t('Restored settlement')
    case 'freeze_withdrawal':
      return t('Froze withdrawals')
    case 'restore_withdrawal':
      return t('Restored withdrawals')
    case 'restore_referral':
      return t('Restored referral commission')
    case 'adjust':
      return t('Adjusted commission')
    default:
      return action
  }
}

/** Shortens a stored JSON snapshot for audit tables; the full value stays in the title. */
export function auditSnippet(value: string): string {
  const text = (value || '').trim()
  if (!text || text === 'null' || text === '{}') return ''
  return text.length > 120 ? `${text.slice(0, 120)}…` : text
}
