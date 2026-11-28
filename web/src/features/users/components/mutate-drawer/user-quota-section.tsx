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
import { Pencil } from 'lucide-react'
import type { UseFormReturn } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { SideDrawerSection } from '@/components/drawer-layout'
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
import { Textarea } from '@/components/ui/textarea'
import { UserLimitsFields } from '@/features/adty-ledger/user-limits-fields'
import { getCurrencyDisplay, getCurrencyLabel } from '@/lib/currency'
import { formatQuota, parseQuotaFromDollars } from '@/lib/format'

import type { UserFormValues } from '../../lib'

interface UserQuotaSectionProps {
  form: UseFormReturn<UserFormValues>
  userId?: number
  isTargetLoaded: boolean
  canAdjustQuota: boolean
  canEditLimits: boolean
  onOpenQuotaDialog: () => void
  onOpenLedgerDialog: () => void
}

export function UserQuotaSection({
  form,
  userId,
  isTargetLoaded,
  canAdjustQuota,
  canEditLimits,
  onOpenQuotaDialog,
  onOpenLedgerDialog,
}: UserQuotaSectionProps) {
  const { t } = useTranslation()
  const { meta: currencyMeta } = getCurrencyDisplay()
  const currencyLabel = getCurrencyLabel()
  const tokensOnly = currencyMeta.kind === 'tokens'

  return (
    <SideDrawerSection>
      <h3 className='text-sm font-medium'>{t('Quota Settings')}</h3>

      <FormField
        control={form.control}
        name='quota_dollars'
        render={({ field }) => (
          <FormItem>
            <FormLabel>
              {t('Remaining Quota ({{currency}})', {
                currency: currencyLabel,
              })}
            </FormLabel>
            <div className='flex gap-2'>
              <FormControl>
                <Input
                  value={
                    tokensOnly
                      ? String(field.value || 0)
                      : (field.value || 0).toFixed(6)
                  }
                  readOnly
                  className='flex-1'
                />
              </FormControl>
              <Button
                type='button'
                variant='outline'
                onClick={onOpenQuotaDialog}
                disabled={!canAdjustQuota || !isTargetLoaded}
              >
                <Pencil className='mr-1 h-4 w-4' />
                {t('Adjust Quota')}
              </Button>
              {userId !== undefined && (
                <Button
                  type='button'
                  variant='outline'
                  onClick={onOpenLedgerDialog}
                  disabled={!isTargetLoaded}
                >
                  {t('Balance ledger')}
                </Button>
              )}
            </div>
            <FormDescription>
              {formatQuota(parseQuotaFromDollars(field.value || 0))}
            </FormDescription>
            <FormMessage />
          </FormItem>
        )}
      />

      <FormField
        control={form.control}
        name='remark'
        render={({ field }) => (
          <FormItem>
            <FormLabel>{t('Remark')}</FormLabel>
            <FormControl>
              <Textarea
                {...field}
                placeholder={t('Admin notes (only visible to admins)')}
                rows={3}
              />
            </FormControl>
            <FormMessage />
          </FormItem>
        )}
      />

      {userId !== undefined && (
        <UserLimitsFields userId={userId} canEdit={canEditLimits} />
      )}
    </SideDrawerSection>
  )
}
