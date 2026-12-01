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
import { Save } from 'lucide-react'
import { useEffect, useRef, useState, type MutableRefObject } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { SettingsPageFormActions } from '../components/settings-page-context'
import { useBatchUpdateOptions } from '../hooks/use-update-option'
import type { UpdateOptionRequest } from '../types'

export type AdtyEpaySettingsDefaults = {
  orderMinutes: number
  channelTimeoutSeconds: number
  totalTimeoutSeconds: number
  queryAfterSeconds: number
  expiredQuerySeconds: number
  unpaidThreshold: number
  probeEnabled: boolean
  probeIntervalMinutes: number
}

export type AdtyEpaySaveHandle = {
  collectChanges: () => {
    valid: boolean
    firstError?: string
    entries: UpdateOptionRequest[]
    applySavedEntry: (entry: UpdateOptionRequest) => void
  }
}

type NumberField = Exclude<keyof AdtyEpaySettingsDefaults, 'probeEnabled'>

const OPTION_KEYS: Record<keyof AdtyEpaySettingsDefaults, string> = {
  orderMinutes: 'adty_topup_setting.epay_order_minutes',
  channelTimeoutSeconds: 'adty_epay_setting.channel_timeout_seconds',
  totalTimeoutSeconds: 'adty_epay_setting.total_timeout_seconds',
  queryAfterSeconds: 'adty_epay_setting.query_after_seconds',
  expiredQuerySeconds: 'adty_epay_setting.expired_query_seconds',
  unpaidThreshold: 'adty_epay_setting.unpaid_threshold',
  probeEnabled: 'adty_epay_setting.probe_enabled',
  probeIntervalMinutes: 'adty_epay_setting.probe_interval_minutes',
}

const OPTION_KEY_TO_FIELD = Object.fromEntries(
  Object.entries(OPTION_KEYS).map(([field, optionKey]) => [optionKey, field])
) as Record<string, keyof AdtyEpaySettingsDefaults>

const NUMBER_FIELDS: Array<{ field: NumberField; min: number; max?: number }> =
  [
    { field: 'orderMinutes', min: 1, max: 120 },
    { field: 'channelTimeoutSeconds', min: 1, max: 30 },
    { field: 'totalTimeoutSeconds', min: 1, max: 30 },
    { field: 'queryAfterSeconds', min: 10, max: 86400 },
    { field: 'expiredQuerySeconds', min: 0, max: 604800 },
    { field: 'unpaidThreshold', min: 0, max: 1000 },
    { field: 'probeIntervalMinutes', min: 1, max: 1440 },
  ]

function toDrafts(values: AdtyEpaySettingsDefaults) {
  const drafts = {} as Record<NumberField, string>
  for (const item of NUMBER_FIELDS) {
    drafts[item.field] = String(values[item.field])
  }
  return drafts
}

function parseStrictNonNegativeInt(raw: string): number | null {
  const trimmed = raw.trim()
  if (trimmed === '' || !/^\d+$/.test(trimmed)) return null
  const parsed = Number(trimmed)
  return Number.isSafeInteger(parsed) ? parsed : null
}

/** Alipay / WeChat ordering rules (adty task 3.6): validity, failover limits, follow-up query, maintenance. */
export function AdtyEpaySettingsSection(props: {
  defaultValues: AdtyEpaySettingsDefaults
  inlineActions?: boolean
  hideActions?: boolean
  saveHandleRef?: MutableRefObject<AdtyEpaySaveHandle | null>
}) {
  const { t } = useTranslation()
  const labels: Record<NumberField, string> = {
    orderMinutes: t('Order validity (minutes)'),
    channelTimeoutSeconds: t('Per-channel timeout (seconds)'),
    totalTimeoutSeconds: t('Total ordering timeout (seconds)'),
    queryAfterSeconds: t('Query unpaid orders after (seconds)'),
    expiredQuerySeconds: t('Keep querying expired orders for (seconds)'),
    unpaidThreshold: t('Unpaid orders in a row before maintenance'),
    probeIntervalMinutes: t('Probe interval (minutes)'),
  }
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const savedRef = useRef(props.defaultValues)
  const [drafts, setDrafts] = useState(() => toDrafts(props.defaultValues))
  const [probeEnabled, setProbeEnabled] = useState(
    props.defaultValues.probeEnabled
  )

  // Reset drafts when the server-provided saved values change.
  const savedKey = JSON.stringify(props.defaultValues)
  useEffect(() => {
    const next: AdtyEpaySettingsDefaults = JSON.parse(savedKey)
    const prevSaved = savedRef.current
    savedRef.current = next
    setDrafts((current) => {
      const updated = { ...current }
      for (const item of NUMBER_FIELDS) {
        if (current[item.field] === String(prevSaved[item.field])) {
          updated[item.field] = String(next[item.field])
        }
      }
      return updated
    })
    setProbeEnabled((current) =>
      current === prevSaved.probeEnabled ? next.probeEnabled : current
    )
  }, [savedKey])

  const values = {} as Record<NumberField, number>
  const errors = {} as Partial<Record<NumberField, string>>
  for (const item of NUMBER_FIELDS) {
    const parsed = parseStrictNonNegativeInt(drafts[item.field])
    values[item.field] = parsed ?? Number.NaN
    if (
      parsed === null ||
      parsed < item.min ||
      (item.max !== undefined && parsed > item.max)
    ) {
      errors[item.field] =
        item.max !== undefined
          ? t('Enter a whole number between {{min}} and {{max}}', {
              min: item.min,
              max: item.max,
            })
          : t('Enter a whole number of at least {{min}}', {
              min: item.min,
            })
    }
  }
  if (
    !errors.channelTimeoutSeconds &&
    !errors.totalTimeoutSeconds &&
    (values.channelTimeoutSeconds > values.totalTimeoutSeconds ||
      values.totalTimeoutSeconds > 30)
  ) {
    errors.totalTimeoutSeconds = t(
      'The total must be at least the per-channel timeout and at most 30 seconds'
    )
  }

  const collectChanges = () => {
    const firstError = Object.values(errors)[0]
    if (firstError) {
      return {
        valid: false,
        firstError,
        entries: [] as UpdateOptionRequest[],
        applySavedEntry: () => {},
      }
    }
    const saved = savedRef.current
    // The server checks per-channel ≤ total against the stored other value,
    // so save the total first when it grows and last when it shrinks.
    const order: NumberField[] =
      values.totalTimeoutSeconds >= saved.totalTimeoutSeconds
        ? ['totalTimeoutSeconds', 'channelTimeoutSeconds']
        : ['channelTimeoutSeconds', 'totalTimeoutSeconds']
    for (const item of NUMBER_FIELDS) {
      if (!order.includes(item.field)) order.push(item.field)
    }

    const entries: UpdateOptionRequest[] = []
    for (const field of order) {
      if (values[field] !== saved[field]) {
        entries.push({
          key: OPTION_KEYS[field],
          value: values[field],
        })
      }
    }
    if (probeEnabled !== saved.probeEnabled) {
      entries.push({
        key: OPTION_KEYS.probeEnabled,
        value: probeEnabled,
      })
    }

    const applySavedEntry = (entry: UpdateOptionRequest) => {
      const field = OPTION_KEY_TO_FIELD[entry.key]
      if (!field) return
      savedRef.current = {
        ...savedRef.current,
        [field]:
          field === 'probeEnabled' ? Boolean(entry.value) : Number(entry.value),
      }
    }

    return { valid: true, entries, applySavedEntry }
  }

  if (props.saveHandleRef) {
    props.saveHandleRef.current = { collectChanges }
  }

  const save = async () => {
    const collected = collectChanges()
    if (!collected.valid) {
      if (collected.firstError) toast.error(collected.firstError)
      return
    }
    await updateBatch(collected.entries, {
      notifyNoChanges: true,
      onItemSaved: collected.applySavedEntry,
    })
  }

  return (
    <SettingsSection title={t('Alipay and WeChat Pay')}>
      {!props.hideActions && !props.inlineActions && (
        <SettingsPageFormActions onSave={save} isSaving={isPending} />
      )}
      <div className='grid max-w-2xl gap-5 sm:grid-cols-2'>
        {NUMBER_FIELDS.map((item) => (
          <div key={item.field} className='space-y-2'>
            <Label htmlFor={`adty-epay-${item.field}`}>
              {labels[item.field]}
            </Label>
            <Input
              id={`adty-epay-${item.field}`}
              type='number'
              min={item.min}
              max={item.max}
              step={1}
              className='w-32'
              value={drafts[item.field]}
              aria-invalid={Boolean(errors[item.field])}
              onChange={(event) =>
                setDrafts((prev) => ({
                  ...prev,
                  [item.field]: event.target.value,
                }))
              }
            />
            {errors[item.field] && (
              <p className='text-destructive text-xs'>{errors[item.field]}</p>
            )}
          </div>
        ))}
        <SettingsSwitchField
          controlId='adty-epay-probe'
          checked={probeEnabled}
          onCheckedChange={setProbeEnabled}
          label={t('Probe channels in maintenance')}
          className='border-border border-t pt-4 sm:col-span-2'
        />
      </div>
      {!props.hideActions && props.inlineActions && (
        <div className='mt-5 flex justify-start'>
          <Button
            variant='brand'
            type='button'
            size='sm'
            onClick={save}
            disabled={isPending}
          >
            <Save data-icon='inline-start' />
            <span>{t('Save Changes')}</span>
          </Button>
        </div>
      )}
    </SettingsSection>
  )
}
