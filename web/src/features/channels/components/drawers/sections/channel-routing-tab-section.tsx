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
import { ArrowRight, Route } from 'lucide-react'
import type { Control } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { LearnMore } from '@/components/learn-more'
import { Alert, AlertDescription } from '@/components/ui/alert'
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
import { PopoverDescription, PopoverTitle } from '@/components/ui/popover'
import { Switch } from '@/components/ui/switch'

import { FIELD_DESCRIPTIONS, FIELD_PLACEHOLDERS } from '../../../constants'
import type { ChannelFormValues } from '../../../lib'
import {
  ModelMappingEditor,
  type ModelMappingDraftRequest,
} from '../../model-mapping-editor'
import {
  ChannelConfigurationBlockCard,
  ChannelConfigurationStatusIndicator,
} from '../channel-configuration'
import {
  formatModelNames,
  MODEL_MAPPING_PREVIEW_FALLBACK,
  type ModelMappingGuardrail,
} from '../channel-mutate-helpers'
import { SubHeading } from './channel-section-headings'

type ChannelRoutingTabSectionProps = {
  control: Control<ChannelFormValues>
  isSubmitting: boolean
  redirectPanelActive: boolean
  modelMappingGuardrail: ModelMappingGuardrail
  currentModelsArray: string[]
  targetModelOptions: string[]
  canBatchMap: boolean
  mappingDraftRequest: ModelMappingDraftRequest | null
  onDraftRequestHandled: () => void
  onCloseRedirectPanel: () => void
  onOpenBatchMapping: () => void
  onAddMissingModels: (missingModels: string[]) => void
  onOpenConnectionSection: () => void
}

export function ChannelRoutingTabSection(props: ChannelRoutingTabSectionProps) {
  const { t } = useTranslation()

  const mappingPreviewPairs =
    props.modelMappingGuardrail.entries.length > 0
      ? props.modelMappingGuardrail.entries.slice(0, 3)
      : MODEL_MAPPING_PREVIEW_FALLBACK
  const remainingMappingCount =
    props.modelMappingGuardrail.entries.length > 3
      ? props.modelMappingGuardrail.entries.length - 3
      : 0

  return (
    <>
      {props.redirectPanelActive ? (
        <Alert>
          <AlertDescription className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
            <span>
              {t('Model mappings are being edited in the floating panel.')}
            </span>
            <Button
              type='button'
              variant='outline'
              size='sm'
              onClick={props.onCloseRedirectPanel}
            >
              {t('Close the panel to edit here')}
            </Button>
          </AlertDescription>
        </Alert>
      ) : (
        <ChannelConfigurationBlockCard
          block='modelMapping'
          control={props.control}
          ariaLabel={t('Model Mapping')}
        >
          {(status) => (
            <FormField
              control={props.control}
              name='model_mapping'
              render={({ field }) => (
                <FormItem className='space-y-3'>
                  <div className='flex flex-col gap-2 sm:flex-row sm:items-start sm:justify-between'>
                    <div className='space-y-1'>
                      <div className='flex items-center gap-2'>
                        <FormLabel className='mb-0'>
                          {t('Model Mapping')}
                        </FormLabel>
                        <ChannelConfigurationStatusIndicator status={status} />
                        <LearnMore
                          triggerProps={{
                            type: 'button',
                            'aria-label': t('How model mapping works'),
                            className: 'size-4 rounded-full',
                          }}
                          contentProps={{
                            collisionPadding: 16,
                            className:
                              'w-96 max-w-[calc(100vw-2rem)] gap-3 p-4 text-sm leading-6',
                          }}
                        >
                          <PopoverTitle className='text-foreground'>
                            {t('Request flow')}
                          </PopoverTitle>
                          <div className='space-y-2 font-mono'>
                            {mappingPreviewPairs.map((pair) => (
                              <div
                                key={`${pair.source}-${pair.target}`}
                                className='grid grid-cols-[minmax(0,1fr)_auto_minmax(0,1fr)] items-start gap-3'
                              >
                                <span className='min-w-0 wrap-anywhere'>
                                  {pair.source}
                                </span>
                                <ArrowRight
                                  className='mt-1 size-4 shrink-0'
                                  aria-hidden='true'
                                />
                                <span className='min-w-0 wrap-anywhere'>
                                  {pair.target}
                                </span>
                              </div>
                            ))}
                            {remainingMappingCount > 0 && (
                              <div>
                                +{remainingMappingCount} {t('more mapping')}
                                {remainingMappingCount > 1 ? 's' : ''}
                              </div>
                            )}
                          </div>
                          <PopoverDescription className='leading-6'>
                            {t(
                              'Users call the model on the left. The platform forwards the request to the upstream model on the right.'
                            )}
                          </PopoverDescription>
                        </LearnMore>
                      </div>
                      <FormDescription>
                        {t(FIELD_DESCRIPTIONS.MODEL_MAPPING)}
                      </FormDescription>
                    </div>
                  </div>
                  <FormControl>
                    <ModelMappingEditor
                      value={field.value || ''}
                      onChange={field.onChange}
                      disabled={props.isSubmitting}
                      sourceModelOptions={props.currentModelsArray}
                      targetModelOptions={props.targetModelOptions}
                      onBatchAdd={
                        props.canBatchMap ? props.onOpenBatchMapping : undefined
                      }
                      draftRequest={
                        props.redirectPanelActive
                          ? null
                          : props.mappingDraftRequest
                      }
                      onDraftRequestHandled={props.onDraftRequestHandled}
                    />
                  </FormControl>
                  {props.modelMappingGuardrail.invalidJson && (
                    <Alert variant='destructive'>
                      <AlertDescription>
                        {t('Model Mapping must be a JSON object like')}{' '}
                        <code className='font-mono'>
                          {'{"gpt-4":"Azure-GPT4"}'}
                        </code>
                        {t('. Please fix the JSON before saving.')}
                      </AlertDescription>
                    </Alert>
                  )}
                  {props.modelMappingGuardrail.missingSourceModels.length >
                    0 && (
                    <Alert className='border-amber-200 bg-amber-50 text-amber-900 dark:border-amber-500/40 dark:bg-amber-500/10 dark:text-amber-50'>
                      <AlertDescription className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
                        <span>
                          {t('Add')}{' '}
                          {formatModelNames(
                            props.modelMappingGuardrail.missingSourceModels
                          )}{' '}
                          {t(
                            'to the Models list so users can use them before the mapping sends traffic upstream.'
                          )}
                        </span>
                        <div className='flex shrink-0 flex-wrap gap-2'>
                          <Button
                            type='button'
                            variant='outline'
                            size='sm'
                            onClick={() =>
                              props.onAddMissingModels(
                                props.modelMappingGuardrail.missingSourceModels
                              )
                            }
                          >
                            {t('Add missing models')}
                          </Button>
                          <Button
                            type='button'
                            variant='ghost'
                            size='sm'
                            onClick={props.onOpenConnectionSection}
                          >
                            {t('View models')}
                          </Button>
                        </div>
                      </AlertDescription>
                    </Alert>
                  )}
                  <FormMessage />
                </FormItem>
              )}
            />
          )}
        </ChannelConfigurationBlockCard>
      )}

      <ChannelConfigurationBlockCard
        block='routingStrategy'
        control={props.control}
        ariaLabel={t('Routing Strategy')}
        className='flex flex-col gap-4'
      >
        {(status) => (
          <>
            <SubHeading
              title={t('Routing Strategy')}
              status={status}
              icon={<Route className='h-3.5 w-3.5' />}
              iconTone='info'
            />
            <div className='grid gap-4 sm:grid-cols-2'>
              <FormField
                control={props.control}
                name='priority'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Priority')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        placeholder='0'
                        {...field}
                        onChange={(e) => field.onChange(Number(e.target.value))}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(FIELD_DESCRIPTIONS.PRIORITY)}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />

              <FormField
                control={props.control}
                name='weight'
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>{t('Weight')}</FormLabel>
                    <FormControl>
                      <Input
                        type='number'
                        placeholder='0'
                        {...field}
                        onChange={(e) => field.onChange(Number(e.target.value))}
                      />
                    </FormControl>
                    <FormDescription>
                      {t(FIELD_DESCRIPTIONS.WEIGHT)}
                    </FormDescription>
                    <FormMessage />
                  </FormItem>
                )}
              />
            </div>

            <FormField
              control={props.control}
              name='test_model'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Test Model')}</FormLabel>
                  <FormControl>
                    <Input
                      placeholder={t(FIELD_PLACEHOLDERS.TEST_MODEL)}
                      {...field}
                    />
                  </FormControl>
                  <FormDescription>
                    {t(FIELD_DESCRIPTIONS.TEST_MODEL)}
                  </FormDescription>
                  <FormMessage />
                </FormItem>
              )}
            />

            <FormField
              control={props.control}
              name='auto_ban'
              render={({ field }) => (
                <FormItem className='flex items-center justify-between'>
                  <div className='space-y-0.5'>
                    <FormLabel>{t('Auto Ban')}</FormLabel>
                    <FormDescription>
                      {t(FIELD_DESCRIPTIONS.AUTO_BAN)}
                    </FormDescription>
                  </div>
                  <FormControl>
                    <Switch
                      checked={field.value === 1}
                      onCheckedChange={(checked) =>
                        field.onChange(checked ? 1 : 0)
                      }
                    />
                  </FormControl>
                </FormItem>
              )}
            />
          </>
        )}
      </ChannelConfigurationBlockCard>
    </>
  )
}
