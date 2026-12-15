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
import { Activity } from 'lucide-react'
import {
  Controller,
  useWatch,
  type FieldPathByValue,
  type UseFormReturn,
} from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  SettingsFormGrid,
  SettingsSwitchField,
} from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { Accordion } from '@/components/ui/accordion'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { SettingsAccordion } from '../components/settings-accordion'
import { monitorSchema, type MonitorValues } from './model-probe-options'

interface ConfigProps {
  form: UseFormReturn<MonitorValues>
  advancedOpen: boolean
  onAdvancedChange: (open: boolean) => void
  busy: boolean
  onProbeNow: () => void
  canProbe: boolean
  probing: boolean
  hasChanges: boolean
}

export function ModelProbeConfigCard(props: ConfigProps) {
  const { t } = useTranslation()
  const form = props.form
  const failure = useWatch({
    control: form.control,
    name: 'status_failure_threshold',
  })
  const toggle = (
    name: FieldPathByValue<MonitorValues, boolean>,
    label: string,
    description: string
  ) => (
    <Controller
      name={name}
      control={form.control}
      render={({ field }) => (
        <SettingsSwitchField
          controlId={name}
          label={label}
          description={description}
          checked={field.value}
          onCheckedChange={field.onChange}
          disabled={props.busy}
        />
      )}
    />
  )
  const numberField = (
    name: FieldPathByValue<MonitorValues, number>,
    label: string
  ) => {
    const rule = monitorSchema.shape[name]
    const min = rule.minValue ?? undefined
    const max = rule.maxValue ?? undefined
    const error = form.formState.errors[name]
    return (
      <div className='min-w-0 space-y-1.5'>
        <Label htmlFor={name}>{label}</Label>
        <Input
          id={name}
          type='number'
          step={1}
          min={min}
          max={max}
          aria-invalid={!!error}
          aria-describedby={`${name}-hint`}
          {...form.register(name, { valueAsNumber: true })}
        />
        <p
          id={`${name}-hint`}
          className={error ? 'text-destructive text-xs' : 'text-dim text-xs'}
        >
          {t('Whole number from {{min}} to {{max}}', { min, max })}
        </p>
      </div>
    )
  }
  return (
    <SettingsSection
      title={t('Channel Status Monitor')}
      bodyClassName='divide-y py-1 sm:py-1'
    >
      <SettingsFormGrid className='gap-y-0'>
        {toggle(
          'uptime_kuma_enabled',
          t('Enable Channel Status Monitor'),
          t('Show monitored groups on Overview and Channel Status.')
        )}
        {toggle(
          'official_status_enabled',
          t('Official status'),
          t('Read provider status feeds without calling models.')
        )}
      </SettingsFormGrid>
      <SettingsFormGrid className='py-4 sm:grid-cols-2'>
        {numberField(
          'official_status_interval_minutes',
          t('Official refresh interval (minutes)')
        )}
        {numberField(
          'status_stale_minutes',
          t('Mark data stale after (minutes)')
        )}
      </SettingsFormGrid>
      <Accordion
        value={props.advancedOpen ? ['advanced'] : []}
        onValueChange={(value) => props.onAdvancedChange(value.length > 0)}
      >
        <SettingsAccordion
          title={t('Advanced settings')}
          value='advanced'
          keepMounted
        >
          <div className='space-y-4 pb-2'>
            {toggle(
              'traffic_enabled',
              t('Real traffic'),
              t(
                'Use the results of actual requests without sending extra requests.'
              )
            )}
            <div className='grid gap-4 sm:grid-cols-3'>
              {numberField('status_min_samples', t('Minimum traffic samples'))}
              {numberField(
                'status_failure_threshold',
                t('Consecutive failures for degraded status')
              )}
              {numberField(
                'status_recovery_threshold',
                t('Consecutive successes for recovery')
              )}
            </div>
            <p className='text-dim text-sm'>
              {t(
                'Below the sample minimum, success rates and latency are hidden. Consecutive failures can still trigger alerts.'
              )}{' '}
              {monitorSchema.shape.status_failure_threshold.safeParse(failure)
                .success &&
                t(
                  'Down after {{count}} consecutive failures, two more than degraded.',
                  { count: failure + 2 }
                )}
            </p>
            <div className='border-t'>
              {toggle(
                'active_probe_enabled',
                t('Paid active probes'),
                t(
                  'Active groups send real model requests on a schedule. Image generation can incur additional costs.'
                )
              )}
            </div>
            <div className='grid gap-4 sm:grid-cols-3'>
              {numberField(
                'model_probe_interval_minutes',
                t('Probe Interval (minutes)')
              )}
              {numberField(
                'image_probe_interval_minutes',
                t('Image Probe Interval (minutes)')
              )}
              {numberField(
                'model_probe_timeout_seconds',
                t('Probe Timeout (seconds)')
              )}
            </div>
            <div className='flex flex-wrap items-center gap-3'>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={props.onProbeNow}
                disabled={props.busy || !props.canProbe || props.hasChanges}
              >
                <Activity aria-hidden='true' />
                {props.probing ? t('Probing...') : t('Probe all active groups')}
              </Button>
              <span className='text-dim text-xs'>
                {props.hasChanges
                  ? t('Please save settings before probing')
                  : t(
                      'Manual probes use enabled active groups and may incur charges.'
                    )}
              </span>
            </div>
          </div>
        </SettingsAccordion>
      </Accordion>
    </SettingsSection>
  )
}
