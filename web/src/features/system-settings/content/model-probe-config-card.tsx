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
import {
  Activity,
  Clock,
  Image as ImageIcon,
  Loader2,
  Save,
  Timer,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import {
  MAX_IMAGE_INTERVAL_MINUTES,
  MAX_INTERVAL_MINUTES,
  MAX_TIMEOUT_SECONDS,
  MIN_IMAGE_INTERVAL_MINUTES,
  MIN_INTERVAL_MINUTES,
  MIN_TIMEOUT_SECONDS,
} from './model-probe-types'

export interface ModelProbeConfigCardProps {
  isEnabled: boolean
  onToggleEnabled: (checked: boolean) => void
  intervalInput: string
  onIntervalChange: (value: string) => void
  imageIntervalInput: string
  onImageIntervalChange: (value: string) => void
  timeoutInput: string
  onTimeoutChange: (value: string) => void
  hasChanges: boolean
  saving: boolean
  isUpdatingToggle: boolean
  probingAll: boolean
  onSaveAll: () => void
  onProbeNow: () => void
}

export function ModelProbeConfigCard(props: ModelProbeConfigCardProps) {
  const { t } = useTranslation()

  return (
    <SettingsSection
      title={t('Channel Status Monitor')}
      description={t(
        'Configure built-in scheduled health probes with a primary probe model per group for Overview and Channel Status pages'
      )}
      bodyClassName='space-y-5'
    >
      <SettingsSwitchField
        checked={props.isEnabled}
        onCheckedChange={props.onToggleEnabled}
        label={t('Enable Channel Status Monitor')}
        description={t(
          "Periodically probe each group's primary model and display 24h channel health across Overview and Channel Status pages"
        )}
        className='py-0'
      />

      <div className='border-border grid max-w-4xl gap-5 border-t pt-5 sm:grid-cols-3'>
        <div className='space-y-1.5'>
          <Label
            htmlFor='model-probe-interval-minutes'
            className='flex items-center gap-1.5 text-[13.5px] leading-snug font-semibold'
          >
            <Clock className='text-muted-foreground size-3.5' />
            {t('Probe Interval (minutes)')}
          </Label>
          <Input
            id='model-probe-interval-minutes'
            type='number'
            min={MIN_INTERVAL_MINUTES}
            max={MAX_INTERVAL_MINUTES}
            step={1}
            value={props.intervalInput}
            onChange={(e) => props.onIntervalChange(e.target.value)}
            className='tabular-nums sm:max-w-40'
          />
          <p className='text-dim text-[12.5px] leading-relaxed'>
            {t(
              'Interval between automatic probe cycles ({{min}}–{{max}} min)',
              {
                min: MIN_INTERVAL_MINUTES,
                max: MAX_INTERVAL_MINUTES,
              }
            )}
          </p>
        </div>

        <div className='space-y-1.5'>
          <Label
            htmlFor='image-probe-interval-minutes'
            className='flex items-center gap-1.5 text-[13.5px] leading-snug font-semibold'
          >
            <ImageIcon className='text-muted-foreground size-3.5' />
            {t('Image Probe Interval (minutes)')}
          </Label>
          <Input
            id='image-probe-interval-minutes'
            type='number'
            min={MIN_IMAGE_INTERVAL_MINUTES}
            max={MAX_IMAGE_INTERVAL_MINUTES}
            step={1}
            value={props.imageIntervalInput}
            onChange={(e) => props.onImageIntervalChange(e.target.value)}
            className='tabular-nums sm:max-w-40'
          />
          <p className='text-dim text-[12.5px] leading-relaxed'>
            {t(
              'Image models run real minimal image generation probes on this longer interval to control cost ({{min}}–{{max}} min)',
              {
                min: MIN_IMAGE_INTERVAL_MINUTES,
                max: MAX_IMAGE_INTERVAL_MINUTES,
              }
            )}
          </p>
        </div>

        <div className='space-y-1.5'>
          <Label
            htmlFor='model-probe-timeout-seconds'
            className='flex items-center gap-1.5 text-[13.5px] leading-snug font-semibold'
          >
            <Timer className='text-muted-foreground size-3.5' />
            {t('Probe Timeout (seconds)')}
          </Label>
          <Input
            id='model-probe-timeout-seconds'
            type='number'
            min={MIN_TIMEOUT_SECONDS}
            max={MAX_TIMEOUT_SECONDS}
            step={1}
            value={props.timeoutInput}
            onChange={(e) => props.onTimeoutChange(e.target.value)}
            className='tabular-nums sm:max-w-40'
          />
          <p className='text-dim text-[12.5px] leading-relaxed'>
            {t('Per-model probe request timeout ({{min}}–{{max}} sec)', {
              min: MIN_TIMEOUT_SECONDS,
              max: MAX_TIMEOUT_SECONDS,
            })}
          </p>
        </div>
      </div>

      <div className='flex flex-wrap items-center gap-2 pt-1'>
        <Button
          type='button'
          variant='brand'
          size='sm'
          onClick={props.onSaveAll}
          disabled={!props.hasChanges || props.saving || props.isUpdatingToggle}
        >
          <Save className='size-4' aria-hidden='true' />
          {props.saving ? t('Saving...') : t('Save Settings')}
        </Button>
        <Button
          type='button'
          variant='outline'
          size='sm'
          onClick={props.onProbeNow}
          disabled={props.probingAll || props.saving || props.hasChanges}
          title={
            props.hasChanges
              ? t('Please save settings before probing')
              : undefined
          }
        >
          {props.probingAll ? (
            <Loader2 className='size-4 animate-spin' aria-hidden='true' />
          ) : (
            <Activity className='size-4' aria-hidden='true' />
          )}
          {props.probingAll ? t('Probing...') : t('Probe Now')}
        </Button>
        {props.hasChanges && (
          <span className='text-muted-foreground text-xs'>
            {t('Please save settings before probing')}
          </span>
        )}
      </div>
    </SettingsSection>
  )
}
