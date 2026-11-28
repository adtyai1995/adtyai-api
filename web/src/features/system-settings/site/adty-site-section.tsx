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

import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { SettingsPageFormActions } from '../components/settings-page-context'
import { SettingsSection } from '@/components/settings/settings-section'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { useBatchUpdateOptions } from '../hooks/use-update-option'
import type { AdtySiteDefaults } from './adty-site-defaults'

type TextField = Exclude<keyof AdtySiteDefaults, 'refund_policy_enabled'>

const WALLET_NOTICE_MAX_LENGTH = 2000

const TEXT_FIELDS: Array<{
  field: TextField
  kind: 'url' | 'email' | 'text' | 'textarea'
  fullWidth?: boolean
}> = [
  { field: 'api_base_url', kind: 'url' },
  { field: 'support_email', kind: 'email' },
  { field: 'telegram_url', kind: 'url' },
  { field: 'support_hours', kind: 'text' },
  { field: 'tawk_property_id', kind: 'text' },
  { field: 'tawk_widget_id', kind: 'text' },
  { field: 'voucher_purchase_url', kind: 'url', fullWidth: true },
  { field: 'wallet_notice', kind: 'textarea', fullWidth: true },
]

const TAWK_ID_PATTERN = /^[A-Za-z0-9_-]{1,64}$/

function isHttpUrl(value: string): boolean {
  try {
    const url = new URL(value)
    return url.protocol === 'http:' || url.protocol === 'https:'
  } catch {
    return false
  }
}

function toDrafts(values: AdtySiteDefaults): Record<TextField, string> {
  const drafts = {} as Record<TextField, string>
  for (const item of TEXT_FIELDS) drafts[item.field] = values[item.field]
  return drafts
}

/** Public site settings (adty task 8.3): API address, support contacts, live chat, wallet notice, voucher link, refund policy. */
export function AdtySiteSection(props: { defaultValues: AdtySiteDefaults }) {
  const { t } = useTranslation()
  const { updateBatch, isPending } = useBatchUpdateOptions()
  const savedRef = useRef(props.defaultValues)
  const [saved, setSaved] = useState(props.defaultValues)
  const [drafts, setDrafts] = useState(() => toDrafts(props.defaultValues))
  const [refundPolicy, setRefundPolicy] = useState(
    props.defaultValues.refund_policy_enabled
  )
  const [showErrors, setShowErrors] = useState(false)

  // Reset drafts when the server-provided saved values change.
  const savedKey = JSON.stringify(props.defaultValues)
  useEffect(() => {
    const next: AdtySiteDefaults = JSON.parse(savedKey)
    const prevSaved = savedRef.current
    savedRef.current = next
    setSaved(next)
    setDrafts((current) => {
      const updated = { ...current }
      for (const item of TEXT_FIELDS) {
        if (current[item.field].trim() === prevSaved[item.field]) {
          updated[item.field] = next[item.field]
        }
      }
      return updated
    })
    setRefundPolicy((current) =>
      current === prevSaved.refund_policy_enabled
        ? next.refund_policy_enabled
        : current
    )
    setShowErrors(false)
  }, [savedKey])

  const labels: Record<TextField, string> = {
    api_base_url: t('API base URL'),
    support_email: t('Support email'),
    telegram_url: t('Telegram link'),
    support_hours: t('Support hours'),
    tawk_property_id: t('Tawk.to property ID'),
    tawk_widget_id: t('Tawk.to widget ID'),
    voucher_purchase_url: t('Voucher Purchase Link'),
    wallet_notice: t('Wallet Notice'),
  }
  const hints: Partial<Record<TextField, string>> = {
    api_base_url: t(
      'Dedicated API calling URL without /v1. Must use a different hostname from the main website domain (website domain rejects model API calls; API domain serves both model APIs and the web console).'
    ),
    support_hours: t(
      'Published in public site metadata for support hours (e.g. 09:00–22:00 UTC+8).'
    ),
    tawk_widget_id: t('Live chat appears when both Tawk.to IDs are set.'),
    voucher_purchase_url: t(
      'External link where users can buy recharge vouchers (must start with http:// or https://).'
    ),
    wallet_notice: t(
      'Notice displayed on the user Wallet page (up to 2000 characters).'
    ),
  }

  const values = {} as Record<TextField, string>
  const errors: Partial<Record<TextField, string>> = {}
  for (const item of TEXT_FIELDS) {
    const value = drafts[item.field].trim()
    values[item.field] = value
    if (value === '') continue
    if (item.kind === 'url' && !isHttpUrl(value)) {
      errors[item.field] = t(
        'Enter a full URL starting with http:// or https://'
      )
    }
    if (item.kind === 'email' && !/^[^\s@]+@[^\s@]+$/.test(value)) {
      errors[item.field] = t('Enter a valid email address')
    }
    if (
      (item.field === 'tawk_property_id' || item.field === 'tawk_widget_id') &&
      !TAWK_ID_PATTERN.test(value)
    ) {
      errors[item.field] = t(
        'Tawk.to IDs may only contain letters, digits, hyphens and underscores (up to 64 characters).'
      )
    }
    if (
      item.field === 'wallet_notice' &&
      [...value].length > WALLET_NOTICE_MAX_LENGTH
    ) {
      errors[item.field] = t('Must be 2000 characters or fewer')
    }
  }

  const isDirty =
    TEXT_FIELDS.some((item) => values[item.field] !== saved[item.field]) ||
    refundPolicy !== saved.refund_policy_enabled
  useDraftNavigation(isDirty)

  const save = async () => {
    if (Object.keys(errors).length > 0) {
      setShowErrors(true)
      return
    }
    const currentSaved = savedRef.current
    const entries: Array<{ key: string; value: string | boolean }> = []
    for (const item of TEXT_FIELDS) {
      if (values[item.field] !== currentSaved[item.field]) {
        entries.push({
          key: `adty_site_setting.${item.field}`,
          value: values[item.field],
        })
      }
    }
    if (refundPolicy !== currentSaved.refund_policy_enabled) {
      entries.push({
        key: 'adty_site_setting.refund_policy_enabled',
        value: refundPolicy,
      })
    }
    await updateBatch(entries, {
      onItemSaved: (entry) => {
        if (entry.key === 'adty_site_setting.refund_policy_enabled') {
          savedRef.current = {
            ...savedRef.current,
            refund_policy_enabled: Boolean(entry.value),
          }
        } else {
          const field = entry.key.replace(
            'adty_site_setting.',
            ''
          ) as TextField
          savedRef.current = {
            ...savedRef.current,
            [field]: String(entry.value),
          }
        }
        setSaved(savedRef.current)
      },
    })
  }

  return (
    <SettingsSection title={t('ADTY AI Site')}>
      <SettingsPageFormActions onSave={save} isSaving={isPending} />
      <div className='grid max-w-3xl gap-5 sm:grid-cols-2'>
        {TEXT_FIELDS.map((item) => {
          const error = showErrors ? errors[item.field] : undefined
          return (
            <div
              key={item.field}
              className={
                item.fullWidth ? 'space-y-2 sm:col-span-2' : 'space-y-2'
              }
            >
              <Label htmlFor={`adty-site-${item.field}`}>
                {labels[item.field]}
              </Label>
              {item.kind === 'textarea' ? (
                <Textarea
                  id={`adty-site-${item.field}`}
                  rows={4}
                  maxLength={WALLET_NOTICE_MAX_LENGTH}
                  value={drafts[item.field]}
                  aria-invalid={Boolean(error)}
                  onChange={(event) =>
                    setDrafts((prev) => ({
                      ...prev,
                      [item.field]: event.target.value,
                    }))
                  }
                />
              ) : (
                <Input
                  id={`adty-site-${item.field}`}
                  type={item.kind === 'text' ? 'text' : item.kind}
                  placeholder={
                    item.field === 'voucher_purchase_url'
                      ? 'https://example.com/vouchers'
                      : undefined
                  }
                  value={drafts[item.field]}
                  aria-invalid={Boolean(error)}
                  onChange={(event) =>
                    setDrafts((prev) => ({
                      ...prev,
                      [item.field]: event.target.value,
                    }))
                  }
                />
              )}
              {error && <p className='text-destructive text-xs'>{error}</p>}
              {!error && hints[item.field] && (
                <p className='text-dim text-[12.5px]'>{hints[item.field]}</p>
              )}
              {item.field === 'wallet_notice' && (
                <p className='text-muted-foreground text-xs'>
                  {t('{{count}} / {{max}} characters', {
                    count: [...drafts.wallet_notice].length,
                    max: WALLET_NOTICE_MAX_LENGTH,
                  })}
                </p>
              )}
            </div>
          )
        })}
        <SettingsSwitchField
          controlId='adty-site-refund-policy'
          checked={refundPolicy}
          onCheckedChange={setRefundPolicy}
          label={t('Show the refund policy')}
          description={t(
            'Adds the refund policy page, its footer link and the sign-up consent.'
          )}
          className='border-border border-t pt-4 sm:col-span-2'
        />
      </div>
    </SettingsSection>
  )
}
