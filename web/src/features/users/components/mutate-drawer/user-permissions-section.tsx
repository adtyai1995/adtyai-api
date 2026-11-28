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
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { SideDrawerSection } from '@/components/drawer-layout'
import { PermissionMatrix } from '@/components/permission-matrix'
import { FormField, FormItem, FormMessage } from '@/components/ui/form'
import { PermissionPresets } from '@/features/adty-admin-permissions/permission-presets'
import {
  ADMIN_PERMISSION_ACTIONS,
  ADMIN_PERMISSION_RESOURCES,
  hasPermission,
  normalizeAdminPermissions,
  type PermissionCatalog,
} from '@/lib/admin-permissions'
import type { AuthUser } from '@/stores/auth-store'

import type { UserFormValues } from '../../lib'

interface UserPermissionsSectionProps {
  form: UseFormReturn<UserFormValues>
  permissionCatalog: PermissionCatalog
  currentUser: AuthUser | null
}

export function UserPermissionsSection({
  form,
  permissionCatalog,
  currentUser,
}: UserPermissionsSectionProps) {
  const { t } = useTranslation()

  return (
    <SideDrawerSection>
      <h3 className='text-sm font-medium'>{t('Admin Permissions')}</h3>
      <p className='text-muted-foreground text-xs'>
        {t(
          'A new administrator has no admin permissions. Turn on what this person needs, or apply a preset.'
        )}
      </p>
      <FormField
        control={form.control}
        name='admin_permissions'
        render={({ field }) => {
          const selected = normalizeAdminPermissions(
            field.value,
            permissionCatalog
          )
          return (
            <FormItem>
              <PermissionPresets
                catalog={permissionCatalog}
                onApply={field.onChange}
              />
              <PermissionMatrix
                resources={permissionCatalog.resources}
                value={selected}
                onChange={field.onChange}
              />
              <FormMessage />
            </FormItem>
          )
        }}
      />
      {currentUser && (
        <p className='text-muted-foreground text-xs'>
          {hasPermission(
            currentUser,
            ADMIN_PERMISSION_RESOURCES.CHANNEL,
            ADMIN_PERMISSION_ACTIONS.SENSITIVE_WRITE
          )
            ? t('Your account can edit sensitive channel settings.')
            : t('Your account cannot edit sensitive channel settings.')}
        </p>
      )}
    </SideDrawerSection>
  )
}
