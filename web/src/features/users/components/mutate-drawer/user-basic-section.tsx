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
import { KeyRound } from 'lucide-react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { SideDrawerSection } from '@/components/drawer-layout'
import { PasswordInput } from '@/components/password-input'
import { PasswordStrength } from '@/components/password-strength'
import { Button } from '@/components/ui/button'
import {
  FormControl,
  FormDescription,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'

import type { UserFormValues } from '../../lib'
import type { User } from '../../types'

interface UserBasicSectionProps {
  form: UseFormReturn<UserFormValues>
  isUpdate: boolean
  siteUser?: User
  canEditAdminPermissions: boolean
  canResetRandomPassword: boolean
  passwordLockedForSiteOwner?: boolean
  isSubmitting: boolean
  onOpenResetPassword: () => void
}

export function UserBasicSection({
  form,
  isUpdate,
  siteUser,
  canEditAdminPermissions,
  canResetRandomPassword,
  passwordLockedForSiteOwner = false,
  isSubmitting,
  onOpenResetPassword,
}: UserBasicSectionProps) {
  const { t } = useTranslation()

  return (
    <SideDrawerSection>
      <h3 className='text-sm font-medium'>{t('Basic Information')}</h3>

      {isUpdate && (
        <dl className='grid grid-cols-2 gap-3 text-sm'>
          <div className='min-w-0'>
            <dt id='user-site-label' className='text-muted-foreground'>
              {t('Site')}
            </dt>
            <dd aria-labelledby='user-site-label' className='break-words'>
              {(siteUser?.site_id ?? 0) === 0
                ? t('Main site')
                : siteUser?.site_name || `${t('Site')} #${siteUser?.site_id}`}
            </dd>
          </div>
          <div>
            <dt id='user-site-id-label' className='text-muted-foreground'>
              {t('Site ID')}
            </dt>
            <dd aria-labelledby='user-site-id-label'>
              {siteUser?.site_id ?? 0}
            </dd>
          </div>
        </dl>
      )}

      <FormField
        control={form.control}
        name='username'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Username')}</FormLabel>
            <FormControl>
              <Input
                {...field}
                placeholder={t('Enter username')}
                disabled={isUpdate}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      {!isUpdate && (
        <FormField
          control={form.control}
          name='role'
          render={({ field }) => {
            const roleOptions = canEditAdminPermissions
              ? [
                  { value: '1', label: t('Common User') },
                  { value: '10', label: t('Admin') },
                ]
              : [{ value: '1', label: t('Common User') }]
            return (
              <FormItem>
                <FormLabel>{t('Role')}</FormLabel>
                <Select
                  items={roleOptions}
                  onValueChange={(value) =>
                    value !== null && field.onChange(Number.parseInt(value, 10))
                  }
                  value={String(field.value)}
                >
                  <FormControl>
                    <SelectTrigger>
                      <SelectValue placeholder={t('Select a role')} />
                    </SelectTrigger>
                  </FormControl>
                  <SelectContent alignItemWithTrigger={false}>
                    <SelectGroup>
                      <SelectItem value='1'>{t('Common User')}</SelectItem>
                      {canEditAdminPermissions && (
                        <SelectItem value='10'>{t('Admin')}</SelectItem>
                      )}
                    </SelectGroup>
                  </SelectContent>
                </Select>
                <FormDescription>
                  {canEditAdminPermissions
                    ? t("Set the user's role (cannot be Root)")
                    : t('Only Root can create administrator accounts.')}
                </FormDescription>
                <FormMessage />
              </FormItem>
            )
          }}
        />
      )}

      <FormField
        control={form.control}
        name='display_name'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Display Name')}</FormLabel>
            <FormControl>
              <Input {...field} placeholder={t('Enter display name')} />
            </FormControl>
            <FormDescription>
              {t('Leave empty to use username')}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='password'
        render={({ field }) => (
          <FormItem>
            <div className='flex items-center justify-between gap-2'>
              <FormLabel>{t('Password')}</FormLabel>
              {isUpdate && (
                <Button
                  type='button'
                  size='sm'
                  variant='outline'
                  disabled={!canResetRandomPassword || isSubmitting}
                  onClick={onOpenResetPassword}
                >
                  <KeyRound className='mr-1 h-3.5 w-3.5' aria-hidden />
                  {t('Reset random password')}
                </Button>
              )}
            </div>
            <FormControl
              describedBy={
                !isUpdate || field.value ? 'user-password-strength' : undefined
              }
            >
              <PasswordInput
                {...field}
                value={field.value ?? ''}
                disabled={passwordLockedForSiteOwner}
                autoComplete='new-password'
                placeholder={
                  isUpdate
                    ? t('Leave empty to keep unchanged')
                    : t('Enter password (8–128 characters)')
                }
              />
            </FormControl>
            {passwordLockedForSiteOwner && (
              <FormDescription>
                {t("Only Root can change a site owner's password.")}
              </FormDescription>
            )}
            <PasswordStrength
              id='user-password-strength'
              value={field.value ?? ''}
              quietWhenEmpty={isUpdate}
            />
            <FormMessage />
          </FormItem>
        )}
      />
    </SideDrawerSection>
  )
}
