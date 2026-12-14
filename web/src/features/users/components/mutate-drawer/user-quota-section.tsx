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
import { toIntlLocale } from '@/i18n/languages'
import { formatCurrencyFromUSD, getCurrencyLabel } from '@/lib/currency'

import type { UserFormValues } from '../../lib'

interface UserQuotaSectionProps {
  form: UseFormReturn<UserFormValues>
  userId?: number
  isTargetLoaded: boolean
  canAdjustQuota: boolean
  onOpenQuotaDialog: () => void
  onOpenLedgerDialog: () => void
}

export function UserQuotaSection({
  form,
  userId,
  isTargetLoaded,
  canAdjustQuota,
  onOpenQuotaDialog,
  onOpenLedgerDialog,
}: UserQuotaSectionProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const currencyLabel = getCurrencyLabel()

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
                  value={(field.value || 0).toFixed(6)}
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
              {formatCurrencyFromUSD(field.value ?? 0, {
                digitsLarge: 6,
                digitsSmall: 6,
                locale,
              })}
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
    </SideDrawerSection>
  )
}
