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
import type { WalletLotProjection } from '@/features/wallet/types'
import type { UserPermissions } from '@/stores/auth-store'

// ============================================================================
// Profile Type Definitions
// ============================================================================

/**
 * Generic API response
 */
export interface ApiResponse<T = unknown> {
  success: boolean
  message?: string
  data?: T
}

/**
 * User profile data
 */
export interface UserProfile {
  has_password?: boolean
  permissions?: UserPermissions
  /** User ID */
  id: number
  /** Username */
  username: string
  /** Display name */
  display_name: string
  /** User role (1=普通用户, 10=管理员, 100=超级管理员) */
  role: number
  /** Email address */
  email?: string
  /** User group */
  group: string
  /** Current quota balance */
  quota: number
  /** Total used quota */
  used_quota: number
  /** Remaining 本金 and 永久赠金 projected from funding lots */
  wallet_lot_projection?: WalletLotProjection
  /** Total request count */
  request_count: number
  /** Account status (1=启用, 2=禁用, 3=待审核, 4=已删除) */
  status: number
  /** Access token (system token) */
  access_token?: string
  /** Account creation timestamp */
  created_time: number
  /** User settings (JSON string) */
  setting?: string
  /** Sidebar module preferences (JSON string or object) */
  sidebar_modules?: string | Record<string, unknown>
  /** Bound Telegram chat ID (notification-only) */
  telegram_id?: string
  /** Forced password rotation flag from /api/user/self */
  must_change_password?: boolean
  /** Forced 2FA rebind flag from /api/user/self */
  twofa_rebind_required?: boolean
  /** Active or closing subsite owner flag */
  adty_site_owner?: boolean
  /** Archived subsite owner flag */
  adty_archived_site_owner?: boolean
}

/**
 * Notification type
 */
export type NotifyType = 'email'

/**
 * Parsed user settings
 */
export interface UserSettings {
  /** Notification type */
  notify_type?: NotifyType
  /** Quota warning threshold in quota units; 0 or absent uses the site default */
  quota_warning_threshold?: number
  /** Receive low balance reminders; absent means on */
  quota_warning_enabled?: boolean
  /** Notification email */
  notification_email?: string
  /** Accept unset model ratio model */
  accept_unset_model_ratio_model?: boolean
  /** Record IP log */
  record_ip_log?: boolean
  /** Receive upstream model update notifications (admin only) */
  upstream_model_update_notify_enabled?: boolean
  /** Receive channel notifications (admin only); absent means on for root only */
  channel_notify_enabled?: boolean
  /** Preferred interface/API response language */
  language?: string
}

/**
 * User update request
 */
export interface UpdateUserRequest {
  display_name?: string
  password?: string
  original_password?: string
}

export interface AccountSecurityResult {
  committed?: boolean
  relogin_required?: boolean
  notification_warning?: boolean
}

export interface EmailBindingFlow extends AccountSecurityResult {
  flow_token: string
  email: string
  current_email?: string
  old_email_required: boolean
  expires_at: number
  resend_at: number
}

/**
 * User settings update request
 */
export interface UpdateUserSettingsRequest {
  notify_type?: NotifyType
  quota_warning_threshold?: number
  quota_warning_enabled?: boolean
  notification_email?: string
  accept_unset_model_ratio_model?: boolean
  record_ip_log?: boolean
  upstream_model_update_notify_enabled?: boolean
  channel_notify_enabled?: boolean
}

/**
 * Account binding item
 */
export interface BindingItem {
  id: string
  label: string
  icon: React.ElementType
  value?: string
  isBound: boolean
  isEnabled: boolean
  onBind: () => void
}

/**
 * Two-Factor Authentication Status
 */
export interface TwoFAStatus {
  enabled: boolean
  locked: boolean
  backup_codes_remaining: number
}
