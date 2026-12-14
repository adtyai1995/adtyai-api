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
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import type { ChatSettings } from '@/lib/site-types'

export function SiteChatConflict(props: {
  server: ChatSettings
  fields: (keyof ChatSettings)[]
  refresh?: 'loading' | 'failed' | 'ready'
  onRetry: () => void
  onUseServer: () => void
  onKeepChanges: () => void
}) {
  const { t } = useTranslation()
  const labels = {
    chat_provider: t('Live chat provider'),
    salesmartly_project: t('SaleSmartly project ID'),
    tawk_property_id: t('Tawk.to property ID'),
    tawk_widget_id: t('Tawk.to widget ID'),
  }
  const providers: Record<string, string> = {
    off: t('Off'),
    tawk: t('Tawk.to'),
    salesmartly: t('SaleSmartly'),
  }
  const server = {
    ...props.server,
    chat_provider: providers[props.server.chat_provider],
  }
  return (
    <Alert className='mt-4 gap-2'>
      <AlertTitle>{t('Live chat settings changed elsewhere.')}</AlertTitle>
      {props.refresh === 'loading' && (
        <AlertDescription>{t('Refreshing...')}</AlertDescription>
      )}
      {props.refresh === 'failed' && (
        <AlertDescription className='flex flex-wrap items-center gap-3'>
          {t('Refresh failed')}
          <Button
            type='button'
            size='sm'
            variant='outline'
            onClick={props.onRetry}
          >
            {t('Retry')}
          </Button>
        </AlertDescription>
      )}
      {props.refresh !== 'loading' && props.refresh !== 'failed' && (
        <>
          {props.fields.length > 0 && (
            <AlertDescription className='min-w-0'>
              {t('Current value')}
              <dl className='mt-1 grid gap-x-4 gap-y-1 sm:grid-cols-[auto_1fr]'>
                {props.fields.map((field) => (
                  <div
                    key={field}
                    className='grid grid-cols-subgrid gap-x-4 sm:col-span-2'
                  >
                    <dt>{labels[field]}</dt>
                    <dd className='text-foreground break-all'>
                      {server[field] || t('Not set')}
                    </dd>
                  </div>
                ))}
              </dl>
            </AlertDescription>
          )}
          <div className='flex flex-wrap gap-2'>
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={props.onUseServer}
            >
              {t('Use server values')}
            </Button>
            <Button
              type='button'
              size='sm'
              variant='outline'
              onClick={props.onKeepChanges}
            >
              {t('Keep my changes')}
            </Button>
          </div>
        </>
      )}
    </Alert>
  )
}
