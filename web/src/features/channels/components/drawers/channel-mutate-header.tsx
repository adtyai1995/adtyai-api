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
import { ArrowLeft, ChevronDown, ClipboardPaste, Server } from 'lucide-react'
import type { RefObject } from 'react'
import { type UseFormReturn, useWatch } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import { sideDrawerHeaderClassName } from '@/components/drawer-layout'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import { IconBadge } from '@/components/ui/icon-badge'
import {
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { cn } from '@/lib/utils'

import type { TaskPluginOption } from '../../api'
import { CHANNEL_STATUS_LABELS } from '../../constants'
import type { ChannelFormValues } from '../../lib'
import type { ChannelProviderTarget } from '../../lib/channel-configuration'
import { ChannelQuickOptions } from '../channel-quick-options'
import { ChannelTypeLogo } from '../channel-type-badge'
import type { PassthroughKind } from '../dialogs/passthrough-warning-dialog'
import { getChannelDrawerDescription } from './channel-mutate-helpers'

type ChannelMutateHeaderProps = {
  form: UseFormReturn<ChannelFormValues>
  isEditing: boolean
  hasChannelData: boolean
  hasChannelError: boolean
  isChannelDetailLoading: boolean
  isSubmitting: boolean
  showProviderPicker: boolean
  providerTarget: ChannelProviderTarget | null
  providerLabel: string
  providerControlRef: RefObject<HTMLButtonElement | null>
  canConfigureProvider: boolean
  currentType: number
  boundTaskPlugin: TaskPluginOption | undefined
  sensitiveLocked: boolean
  viewportWide: boolean
  onToggleProviderPicker: () => void
  onPasteConnectionInfo: () => void
  confirmEnablePassthrough: (kind: PassthroughKind) => Promise<boolean>
}

export function ChannelMutateHeader(props: ChannelMutateHeaderProps) {
  const { t } = useTranslation()

  const currentStatus = useWatch({
    control: props.form.control,
    name: 'status',
  })

  const description = getChannelDrawerDescription({
    showProviderPicker: props.showProviderPicker,
    providerTarget: props.providerTarget,
    providerLabel: props.providerLabel,
    isEditing: props.isEditing,
    t,
  })

  return (
    <SheetHeader className={sideDrawerHeaderClassName('pr-12 sm:pr-14')}>
      <div className='flex flex-col gap-2'>
        <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
          <div className='flex min-w-0 items-center gap-2 sm:gap-3'>
            <SheetTitle className='flex shrink-0 items-center gap-2 sm:gap-3'>
              <IconBadge tone='info' size='title'>
                <Server className='size-5' />
              </IconBadge>
              <span>
                {props.isEditing ? t('Edit Channel') : t('Create Channel')}
              </span>
            </SheetTitle>
            {(!props.showProviderPicker || props.providerTarget) && (
              <Button
                ref={props.providerControlRef}
                type='button'
                variant='outline'
                aria-label={
                  props.showProviderPicker
                    ? t('Back to configuration')
                    : t('Change provider')
                }
                aria-description={props.providerLabel}
                title={props.providerLabel}
                className='min-w-0 shrink gap-2 sm:max-w-md'
                disabled={
                  props.isSubmitting ||
                  (!props.showProviderPicker &&
                    (!props.canConfigureProvider ||
                      (props.isEditing && !props.hasChannelData)))
                }
                onClick={props.onToggleProviderPicker}
              >
                {props.showProviderPicker ? (
                  <>
                    <ArrowLeft className='size-4' aria-hidden='true' />
                    <span className='shrink-0 sm:hidden'>{t('Back')}</span>
                    <span className='hidden shrink-0 sm:inline'>
                      {t('Back to configuration')}
                    </span>
                  </>
                ) : (
                  <ChannelTypeLogo
                    type={props.currentType}
                    plugin={props.boundTaskPlugin}
                    size={18}
                  />
                )}
                <span className='min-w-0 truncate'>{props.providerLabel}</span>
                {!props.showProviderPicker && (
                  <>
                    <span className='hidden shrink-0 sm:inline'>
                      {t('Change provider')}
                    </span>
                    <ChevronDown className='size-4' aria-hidden='true' />
                  </>
                )}
              </Button>
            )}
          </div>
          {!props.isEditing && !props.showProviderPicker && (
            <Button
              type='button'
              variant='outline'
              size='sm'
              className='shrink-0'
              onClick={props.onPasteConnectionInfo}
            >
              <ClipboardPaste className='size-4' />
              <span>{t('Paste Connection Info')}</span>
            </Button>
          )}
        </div>
        <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
          <div className='flex min-w-0 flex-wrap items-center gap-2 sm:flex-1'>
            {props.isEditing && props.hasChannelData && (
              <Badge variant='secondary' className='shrink-0'>
                {t(
                  CHANNEL_STATUS_LABELS[
                    currentStatus as keyof typeof CHANNEL_STATUS_LABELS
                  ] || 'Unknown'
                )}
              </Badge>
            )}
            <SheetDescription
              className={cn(
                props.showProviderPicker && props.providerTarget && 'truncate'
              )}
              title={
                props.showProviderPicker && props.providerTarget
                  ? description
                  : undefined
              }
            >
              {description}
            </SheetDescription>
          </div>
          {props.viewportWide &&
            !props.showProviderPicker &&
            !props.hasChannelError &&
            !props.isChannelDetailLoading && (
              <ChannelQuickOptions
                form={props.form}
                layout='inline'
                channelType={props.currentType}
                sensitiveLocked={props.sensitiveLocked}
                disabled={props.isSubmitting}
                className='sm:justify-end'
                confirmEnablePassthrough={props.confirmEnablePassthrough}
              />
            )}
        </div>
      </div>
    </SheetHeader>
  )
}
