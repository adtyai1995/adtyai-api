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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'

import { SettingsPageFormActions } from '../components/settings-page-context'
import { useBatchUpdateOptions } from '../hooks/use-update-option'

type NumberKey = 'default_rpm' | 'default_tpm' | 'default_concurrency'

export type AdtyUserLimitDefaults = {
  enabled: boolean
  default_rpm: number
  default_tpm: number
  default_concurrency: number
}

const NUMBER_KEYS: NumberKey[] = [
  'default_rpm',
  'default_tpm',
  'default_concurrency',
]

function parseNonNegativeInteger(raw: string): number | null {
  const trimmed = raw.trim()
  if (trimmed === '' || !/^\d+$/.test(trimmed)) {
    return null
  }
  const value = Number(trimmed)
  return Number.isSafeInteger(value) && value >= 0 ? value : null
}

/** Per-user RPM, TPM and concurrency defaults (adty task 7.4); 0 means no limit. */
export function AdtyUserLimitSection(props: {
  defaultValues: AdtyUserLimitDefaults
}) {
  const { t } = useTranslation()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const savedRef = useRef<AdtyUserLimitDefaults>(props.defaultValues)
  const labels: Record<NumberKey, string> = {
    default_rpm: t('Requests per minute (RPM)'),
    default_tpm: t('Tokens per minute (TPM)'),
    default_concurrency: t('Concurrent requests'),
  }
  const [enabled, setEnabled] = useState(props.defaultValues.enabled)
  const [drafts, setDrafts] = useState<Record<NumberKey, string>>({
    default_rpm: String(props.defaultValues.default_rpm),
    default_tpm: String(props.defaultValues.default_tpm),
    default_concurrency: String(props.defaultValues.default_concurrency),
  })
  const savedKey = JSON.stringify(props.defaultValues)
  useEffect(() => {
    const next: AdtyUserLimitDefaults = JSON.parse(savedKey)
    const prevSaved = savedRef.current
    savedRef.current = next
    setEnabled((current) =>
      current === prevSaved.enabled ? next.enabled : current
    )
    setDrafts((current) => {
      const updated = { ...current }
      for (const key of NUMBER_KEYS) {
        if (current[key] === String(prevSaved[key])) {
          updated[key] = String(next[key])
        }
      }
      return updated
    })
  }, [savedKey])

  const parsedValues = {} as Record<NumberKey, number | null>
  const invalid: NumberKey[] = []
  for (const key of NUMBER_KEYS) {
    const parsed = parseNonNegativeInteger(drafts[key])
    parsedValues[key] = parsed
    if (parsed === null) {
      invalid.push(key)
    }
  }

  const save = async () => {
    if (invalid.length > 0) {
      toast.error(t('Value must be a non-negative integer'))
      return
    }
    const saved = savedRef.current
    const entries: Array<{ key: string; value: number | boolean }> = []
    for (const key of NUMBER_KEYS) {
      const value = parsedValues[key]
      if (value !== null && value !== saved[key]) {
        entries.push({
          key: `adty_limit_setting.${key}`,
          value,
        })
      }
    }
    if (enabled !== saved.enabled) {
      entries.push({
        key: 'adty_limit_setting.enabled',
        value: enabled,
      })
    }

    await updateBatch(entries, {
      notifyNoChanges: true,
      onItemSaved: (entry) => {
        if (entry.key === 'adty_limit_setting.enabled') {
          savedRef.current = {
            ...savedRef.current,
            enabled: Boolean(entry.value),
          }
          return
        }
        const field = entry.key.replace('adty_limit_setting.', '') as NumberKey
        if (NUMBER_KEYS.includes(field)) {
          savedRef.current = {
            ...savedRef.current,
            [field]: Number(entry.value),
          }
        }
      },
    })
  }

  return (
    <SettingsSection title={t('Per-user limits')} bodyClassName='space-y-5'>
      <SettingsPageFormActions onSave={save} isSaving={isPending} />
      <p className='text-dim max-w-[80ch] text-[13px] leading-relaxed'>
        {t(
          'Defaults for every user; 0 means no limit. A user can have their own values in the user editor. TPM is counted after each request finishes, so large requests started in the same minute are not stopped.'
        )}
      </p>
      <SettingsSwitchField
        controlId='adty-limit-enabled'
        checked={enabled}
        onCheckedChange={setEnabled}
        label={t('Enable per-user limits')}
        className='py-1'
      />
      <div className='grid max-w-2xl gap-4 sm:grid-cols-3'>
        {NUMBER_KEYS.map((key) => {
          const isInvalid = invalid.includes(key)
          return (
            <div key={key} className='space-y-2'>
              <Label htmlFor={`adty-limit-${key}`}>{labels[key]}</Label>
              <Input
                id={`adty-limit-${key}`}
                type='number'
                min={0}
                step={1}
                className='sm:max-w-44'
                value={drafts[key]}
                aria-invalid={isInvalid}
                onChange={(event) =>
                  setDrafts((prev) => ({ ...prev, [key]: event.target.value }))
                }
              />
              {isInvalid && (
                <p className='text-destructive text-xs' role='alert'>
                  {t('Value must be a non-negative integer')}
                </p>
              )}
            </div>
          )
        })}
      </div>
    </SettingsSection>
  )
}
