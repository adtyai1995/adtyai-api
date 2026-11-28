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
import { ArrowRightLeft, PanelLeftOpen } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { getServerErrorMessage } from '@/lib/server-error-message'

import { UpstreamModelSelection } from '../../upstream-model-selection'

type ModelDiscoveryView = {
  status: 'idle' | 'loading' | 'success' | 'error' | 'stale'
  models: string[]
  error?: unknown
}

type ChannelModelsDiscoveryPanelProps = {
  discovery: ModelDiscoveryView
  isEditing: boolean
  isBatchMode: boolean
  previewModels: boolean
  currentModelsArray: string[]
  initialModels: string[]
  redirectModelList: string[]
  redirectModelKeyList: string[]
  upstreamAliases: Record<string, string>
  viewportWide: boolean
  redirectPanelOpen: boolean
  onModelsChange: (selected: string[]) => void
  onFetchModels: () => Promise<void> | void
  onFetchedRedirect: (model: string) => void
  onToggleRedirectPanel: () => void
  onOpenUpstreamBatchMapping: () => void
}

export function ChannelModelsDiscoveryPanel(
  props: ChannelModelsDiscoveryPanelProps
) {
  const { t } = useTranslation()

  return (
    <div aria-live='polite' className='mt-4 space-y-3'>
      {props.discovery.status === 'loading' && (
        <LoadingState
          className='min-h-0 py-4'
          message={t('Fetching models...')}
        />
      )}
      {props.discovery.status === 'error' && (
        <ErrorState
          className='min-h-0 p-3'
          title={t('Failed to fetch models')}
          description={getServerErrorMessage(
            props.discovery.error,
            t('Failed to fetch models')
          )}
          onRetry={() => {
            void props.onFetchModels()
          }}
        />
      )}
      {props.discovery.status === 'stale' && (
        <Alert>
          <AlertDescription>
            {t(
              'Connection settings changed. Fetch models again to refresh the list.'
            )}
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={props.onFetchModels}
            >
              {t('Fetch Models')}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      {props.discovery.status === 'success' &&
        props.discovery.models.length === 0 && (
          <EmptyState
            className='min-h-0 p-3'
            title={t('No models returned by the upstream')}
            description={t(
              'You can add models manually or try fetching again.'
            )}
            action={
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={props.onFetchModels}
              >
                {t('Retry')}
              </Button>
            }
          />
        )}
      {props.discovery.status === 'success' &&
        props.discovery.models.length > 0 && (
          <div className='space-y-3'>
            <UpstreamModelSelection
              models={props.discovery.models}
              selected={props.currentModelsArray}
              existingModels={
                props.isEditing ? props.initialModels : props.currentModelsArray
              }
              onChange={props.onModelsChange}
              showChanges={props.isEditing}
              redirectModels={props.redirectModelList}
              redirectSourceModels={props.redirectModelKeyList}
              onRedirectModel={props.onFetchedRedirect}
              aliases={props.upstreamAliases}
            />
            <div className='flex flex-wrap items-center justify-between gap-2'>
              <p className='text-dim text-[12.5px]'>
                {t(
                  'Redirect fetched upstream names to the names your users call.'
                )}
              </p>
              <div className='flex flex-wrap gap-2'>
                {props.viewportWide && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    onClick={props.onToggleRedirectPanel}
                  >
                    <PanelLeftOpen aria-hidden='true' />
                    {props.redirectPanelOpen
                      ? t('Hide redirect panel')
                      : t('Redirect panel')}
                  </Button>
                )}
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  onClick={props.onOpenUpstreamBatchMapping}
                >
                  <ArrowRightLeft aria-hidden='true' />
                  {t('Batch redirect')}
                </Button>
              </div>
            </div>
          </div>
        )}
      {props.isEditing && !props.previewModels && (
        <p className='text-dim text-[12.5px]'>
          {t('Model discovery uses the saved channel connection settings.')}
        </p>
      )}
      {!props.isEditing && props.isBatchMode && (
        <p className='text-dim text-[12.5px]'>
          {t('Model discovery uses the first key; other keys are not tested.')}
        </p>
      )}
    </div>
  )
}
