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
import { CheckCircle2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { Alert, AlertDescription } from '@/components/ui/alert'

import type { AdminSite } from '../types'

export type CreatedSiteResult = {
  site: AdminSite
  ownerUsername: string
  ownerPassword: string
}

export function OpenSiteResultView(props: {
  result: CreatedSiteResult
  automationOn: boolean
}) {
  const { t } = useTranslation()
  const { result, automationOn } = props
  const createdSite = result.site
  const createdHost =
    createdSite.host || `${createdSite.subdomain}.${createdSite.root_domain}`

  return (
    <div className='flex flex-col gap-4'>
      <div className='border-success/40 bg-success/5 flex items-start gap-3 rounded-lg border p-3'>
        <CheckCircle2 className='text-success mt-0.5 size-5 shrink-0' />
        <div className='flex flex-col gap-1 text-sm'>
          <p className='font-medium'>
            {t('Reseller site #{{id}} is now active', { id: createdSite.id })}
          </p>
          <p className='text-muted-foreground text-xs'>
            {t(
              'Standalone site owner account {{name}} (#{{id}}) has been created. Save the initial password now — it will not be shown again.',
              {
                name: result.ownerUsername,
                id: createdSite.owner_user_id,
              }
            )}
          </p>
        </div>
      </div>

      <dl className='grid gap-3 rounded-lg border p-3 text-sm sm:grid-cols-2'>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground text-xs'>
            {t('Owner username')}
          </dt>
          <dd className='flex items-center gap-2 font-mono text-sm break-all'>
            <span>{result.ownerUsername}</span>
            <CopyButton
              value={result.ownerUsername}
              size='sm'
              variant='outline'
              aria-label={t('Copy owner username')}
            />
          </dd>
        </div>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground text-xs'>
            {t('Initial password')}
          </dt>
          <dd className='flex items-center gap-2 font-mono text-sm break-all'>
            <span>{result.ownerPassword}</span>
            <CopyButton
              value={result.ownerPassword}
              size='sm'
              variant='outline'
              aria-label={t('Copy password')}
            />
          </dd>
        </div>
        <div className='flex flex-col gap-1 sm:col-span-2'>
          <dt className='text-muted-foreground text-xs'>
            {t('Website address')}
          </dt>
          <dd className='flex items-center gap-2 font-mono text-sm break-all'>
            <span>{createdHost}</span>
            <CopyButton
              value={`https://${createdHost}`}
              size='sm'
              variant='outline'
              aria-label={t('Copy link')}
            />
          </dd>
        </div>
        <div className='flex flex-col gap-1 sm:col-span-2'>
          <dt className='text-muted-foreground text-xs'>{t('API address')}</dt>
          <dd className='flex items-center gap-2 text-sm break-all'>
            {createdSite.api_host ? (
              <>
                <span className='font-mono'>{createdSite.api_host}</span>
                <CopyButton
                  value={`https://${createdSite.api_host}`}
                  size='sm'
                  variant='outline'
                  aria-label={t('Copy link')}
                />
              </>
            ) : (
              <span className='text-muted-foreground'>
                {t('Configure a custom API domain after opening')}
              </span>
            )}
          </dd>
        </div>
        <div className='flex flex-col gap-0.5'>
          <dt className='text-muted-foreground text-xs'>
            {t('Effective cost factor')}
          </dt>
          <dd className='tabular-nums'>
            {createdSite.effective_cost_factor ||
              createdSite.cost_factor ||
              t('Follow site level')}
          </dd>
        </div>
        <div className='flex flex-col gap-0.5'>
          <dt className='text-muted-foreground text-xs'>{t('Site level')}</dt>
          <dd>
            {createdSite.tier_code
              ? `${createdSite.tier_code} (${createdSite.tier_mode === 'manual' ? t('Pinned') : t('Automatic')})`
              : t('Automatic')}
          </dd>
        </div>
      </dl>

      {automationOn && (
        <Alert>
          <AlertDescription className='text-xs'>
            {t(
              'Platform DNS records and TLS certificates are provisioning in the background. Open site details to monitor readiness or retry failed steps.'
            )}
          </AlertDescription>
        </Alert>
      )}
    </div>
  )
}
