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
import {
  Box,
  CreditCard,
  Layout,
  Route,
  Settings,
  Shield,
  ShieldAlert,
  Wrench,
} from 'lucide-react'

import {
  AUTH_SECTIONS_META,
  BILLING_SECTIONS_META,
  buildSystemSettingsNavItems,
  CONTENT_SECTIONS_META,
  MODELS_SECTIONS_META,
  OPERATIONS_SECTIONS_META,
  POLICY_SECTIONS_META,
  SECURITY_SECTIONS_META,
  SITE_SECTIONS_META,
} from '@/lib/system-settings-sections'

import type { NavGroup, SidebarBadges, SidebarView } from '../types'

function getSystemSettingsNavGroups(
  t: TFunction,
  badges: SidebarBadges = {}
): NavGroup[] {
  return [
    {
      id: 'system-administration',
      title: t('System Administration'),
      items: [
        {
          title: t('Site & Branding'),
          icon: Settings,
          items: buildSystemSettingsNavItems(
            '/system-settings/site',
            SITE_SECTIONS_META,
            t
          ),
        },
        {
          title: t('Authentication'),
          icon: Shield,
          items: buildSystemSettingsNavItems(
            '/system-settings/auth',
            AUTH_SECTIONS_META,
            t
          ),
        },
        {
          title: t('Billing & Payment'),
          icon: CreditCard,
          badge: badges.modelPricing,
          items: buildSystemSettingsNavItems(
            '/system-settings/billing',
            BILLING_SECTIONS_META,
            t,
            { 'model-pricing': badges.modelPricing }
          ),
        },
        {
          title: t('Models'),
          icon: Box,
          items: buildSystemSettingsNavItems(
            '/system-settings/models',
            MODELS_SECTIONS_META,
            t
          ),
        },
        {
          title: t('Request policies'),
          icon: Route,
          items: buildSystemSettingsNavItems(
            '/system-settings/request-policies',
            POLICY_SECTIONS_META,
            t
          ),
        },
        {
          title: t('Security & Limits'),
          icon: ShieldAlert,
          items: buildSystemSettingsNavItems(
            '/system-settings/security',
            SECURITY_SECTIONS_META,
            t
          ),
        },
        {
          title: t('Console Content'),
          icon: Layout,
          items: buildSystemSettingsNavItems(
            '/system-settings/content',
            CONTENT_SECTIONS_META,
            t
          ),
        },
        {
          title: t('Operations'),
          icon: Wrench,
          items: buildSystemSettingsNavItems(
            '/system-settings/operations',
            OPERATIONS_SECTIONS_META,
            t
          ),
        },
      ],
    },
  ]
}

export const SYSTEM_SETTINGS_VIEW: SidebarView = {
  id: 'system-settings',
  pathPattern: /^\/system-settings(\/|$)/,
  parent: {
    to: '/dashboard/overview',
    label: 'Back to Dashboard',
  },
  getNavGroups: getSystemSettingsNavGroups,
}
