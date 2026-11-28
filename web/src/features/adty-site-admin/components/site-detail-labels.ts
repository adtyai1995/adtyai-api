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
export function closeMailBatchStatusLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status) {
    case 'active':
      return t('Active')
    case 'queued':
      return t('Queued')
    case 'sending':
    case 'running':
      return t('Sending')
    case 'complete':
    case 'completed':
    case 'done':
      return t('Completed')
    case 'retryable':
    case 'retry':
    case 'retrying':
      return t('Retrying')
    case 'failed':
      return t('Failed')
    case 'superseded':
      return t('Superseded')
    case 'none':
    case '':
      return '-'
    default:
      return status
  }
}

export function closeMailRecipientStatusLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status) {
    case 'pending':
    case 'queued':
      return t('Pending')
    case 'sending':
      return t('Sending')
    case 'success':
    case 'sent':
    case 'delivered':
    case 'confirmed':
      return t('Delivered')
    case 'failed':
      return t('Failed')
    case 'review':
      return t('Needs review')
    case 'skipped':
      return t('Skipped')
    default:
      return status
  }
}

export function adminDomainStatusLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status) {
    case 'active':
      return t('Active')
    case 'pending':
      return t('Waiting for DNS')
    case 'failed':
      return t('Failed')
    case 'removed':
      return t('Removed')
    case 'disabled':
      return t('Disabled')
    default:
      return status
  }
}

export function adminDomainSslLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status) {
    case 'active':
    case 'ready':
      return t('Active')
    case 'pending':
    case 'pending_validation':
    case 'validating':
      return t('Pending')
    case 'failed':
      return t('Failed')
    case 'none':
    case '':
      return '-'
    default:
      return status
  }
}

export function adminEdgeCertLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status) {
    case 'ready':
      return t('Certificate ready')
    case 'issuing':
      return t('Issuing certificate')
    case 'failed':
      return t('Issuance failed')
    case 'waiting_dns':
      return t('Waiting for DNS')
    default:
      return status
  }
}

export function platformWildcardCertName(hostname: string): string {
  const normalized = hostname.trim().toLowerCase()
  const dot = normalized.indexOf('.')
  return dot > 0 && dot + 1 < normalized.length
    ? `*.${normalized.slice(dot + 1)}`
    : ''
}

export function adminDomainAutomationLabel(
  state: string,
  t: (key: string) => string
): string {
  switch (state) {
    case 'queued':
      return t('Domain automation: Queued')
    case 'validating':
      return t('Domain automation: Validating')
    case 'ready':
      return t('Domain automation: Ready')
    case 'retry':
      return t('Domain automation: Retrying')
    case 'redirect_only':
      return t('Domain automation: Redirect only')
    case 'removed':
      return t('Domain automation: Removed')
    default:
      return state
  }
}

export function adminSenderStatusLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status) {
    case 'verified':
      return t('Verified')
    case 'pending':
      return t('Waiting for DNS')
    case 'failed':
      return t('Verification failed')
    case 'disabled':
      return t('Turned off')
    case 'removing':
      return t('Removing')
    default:
      return status
  }
}

export function siteAuditActionLabel(
  action: string,
  t: (key: string) => string
): string {
  switch (action) {
    case 'open':
      return t('Open site')
    case 'approve':
      return t('Approve')
    case 'reject':
      return t('Reject')
    case 'pause':
      return t('Pause')
    case 'resume':
      return t('Resume')
    case 'adjust':
      return t('Adjust')
    case 'paused_repair':
      return t('Paused repair')
    case 'close_request':
      return t('Request to close this site')
    case 'close_schedule':
      return t('Schedule close')
    case 'close_reschedule':
      return t('Reschedule close')
    case 'close':
      return t('Close')
    case 'delete':
      return t('Delete site')
    case 'notice_takedown':
      return t('Take down notice')
    case 'customer_review':
      return t('Review this customer')
    case 'customer_terms_recover':
      return t('Recover customer terms')
    case 'earning_review':
      return t('Review earnings')
    case 'margin.root_credit':
      return t('Root direct margin credit')
    case 'customer.balance_credit':
      return t('Manual customer balance credit')
    case 'team.balance_credit':
      return t('Manual team balance credit')
    case 'tier.principal_adjust':
      return t('Tier principal adjustment')
    case 'settlement_resume':
      return t('Resume settlement')
    case 'close_mail_retry':
      return t('Retry')
    case 'close_mail_delivered':
      return t('Confirm delivered')
    case 'report_resolved':
      return t('Resolve report')
    case 'report_dismissed':
      return t('Dismiss report')
    case 'staff.create':
      return t('Create staff account')
    case 'staff.update':
      return t('Edit staff account')
    case 'staff.password':
      return t('Reset staff password')
    case 'staff.delete':
      return t('Delete staff account')
    case 'staff.customer.disable':
      return t('Disable customer')
    case 'staff.balance_request':
      return t('Request balance change')
    case 'staff.balance_review':
      return t('Review balance request')
    default:
      return action
  }
}
