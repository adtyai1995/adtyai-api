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
import { toast } from 'sonner'

type RecoveryResult = {
  recovery_required?: boolean
  post_commit_warnings?: string[]
  data?: unknown
}

const RECOVERY_LABELS: Record<string, string> = {
  policy_reload_failed: 'Permission policy reload failed.',
  auth_cache_publish_failed: 'Authentication cache synchronization failed.',
  session_revoke_failed: 'User session revocation failed.',
  staff_session_revoke_failed: 'Staff session revocation failed.',
}

/** Reports committed writes and returns whether a security update still needs recovery. */
export function notifyUserMutation(
  result: RecoveryResult,
  successMessage: string,
  t: (key: string) => string
): boolean {
  const warnings = new Set(result.post_commit_warnings ?? [])
  if (result.data && typeof result.data === 'object') {
    const nested = result.data as Record<string, unknown>
    if (nested.cache_sync_failed === true) {
      warnings.add('auth_cache_publish_failed')
    }
    if (nested.session_revoke_failed === true) {
      warnings.add('session_revoke_failed')
    }
  }
  if (!result.recovery_required && warnings.size === 0) {
    toast.success(successMessage)
    return false
  }
  const details = [...warnings].map((warning) =>
    t(RECOVERY_LABELS[warning] ?? 'A follow-up security update failed.')
  )
  details.push(
    t('Ask an operator to verify and recover the pending security updates.')
  )
  toast.warning(
    t(
      'Account changes were saved, but follow-up security updates need attention. Do not repeat the operation.'
    ),
    { description: details.join(' '), duration: Infinity, closeButton: true }
  )
  return true
}
