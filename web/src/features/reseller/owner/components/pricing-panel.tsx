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
import { useId, useMemo, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { toIntlLocale } from '@/i18n/languages'
import { pickContentText, toContentLang } from '@/lib/adty-lang'
import { formatTimestamp, getCachedNumberFormat } from '@/lib/format'
import { compareGroupNames } from '@/lib/group-name-order'

import { getOwnerSite, savePricing, siteOwnerKeys } from '../api'
import { useVerifiedOwnerMutation } from '../hooks/use-verified-owner-mutation'
import {
  acceptRetailSave,
  MAX_RETAIL_MULTIPLIER,
  MIN_RETAIL_MULTIPLIER,
  pendingIncreases,
  retailDraft,
  validRetailMarkup,
  type RetailDraft,
} from '../lib/site-owner'
import type { OwnerSite } from '../types'
import { PricingHistory } from './pricing-history'

function RetailField(props: {
  label: string
  value: string
  placeholder: string
  disabled: boolean
  valid: boolean
  onChange: (value: string) => void
  children: React.ReactNode
}) {
  const { t } = useTranslation()
  const id = useId()
  return (
    <div className='flex min-w-0 flex-col gap-1.5'>
      <Label htmlFor={id} className='leading-snug wrap-anywhere'>
        {props.label}
      </Label>
      <Input
        id={id}
        type='number'
        min={MIN_RETAIL_MULTIPLIER}
        max={MAX_RETAIL_MULTIPLIER}
        step='any'
        inputMode='decimal'
        placeholder={props.placeholder}
        value={props.value}
        disabled={props.disabled}
        aria-invalid={!props.valid}
        aria-describedby={`${id}-hint`}
        onChange={(event) => props.onChange(event.target.value)}
      />
      <div
        id={`${id}-hint`}
        className='text-muted-foreground text-[13px] tabular-nums'
      >
        {props.valid ? (
          props.children
        ) : (
          <p role='alert' className='text-destructive'>
            {t(
              'Retail multiplier must be between 1 and 10 (up to 4 decimal places).'
            )}
          </p>
        )}
      </div>
    </div>
  )
}

export function PricingPanel(props: { site: OwnerSite }) {
  const { t, i18n } = useTranslation()
  const site = props.site
  const language = i18n.resolvedLanguage || i18n.language
  const lang = toContentLang(language)
  const format = getCachedNumberFormat(toIntlLocale(language), {
    maximumSignificantDigits: 14,
    useGrouping: false,
  }).format
  // The owner center owns this query. Observe failures and retry the same scoped request.
  const siteQuery = useAuthQuery({
    queryKey: siteOwnerKeys.site,
    queryFn: getOwnerSite,
    enabled: false,
  })
  const groups = useMemo(() => {
    if (!Array.isArray(site.pricing_groups)) return null
    return site.pricing_groups
      .map((group) => ({
        id: group.id,
        name: pickContentText(group.names, lang) || group.id,
        ratio: Number(group.base_ratio),
      }))
      .sort((a, b) => compareGroupNames(a.name, b.name))
  }, [site.pricing_groups, lang])
  const saved = useMemo(
    () => retailDraft(site.prices, site.pricing_version),
    [site.prices, site.pricing_version]
  )
  const [local, setLocal] = useState<RetailDraft | null>(null)
  const save = useVerifiedOwnerMutation<
    RetailDraft,
    { submitted: RetailDraft; version: number }
  >({
    action: 'pricing',
    target: () => 0,
    run: async (submitted, proof) => {
      const groupMarkups = new Map(submitted.edits)
      const defaultMarkup = groupMarkups.get('')
      groupMarkups.delete('')
      const result = await savePricing(
        {
          expected_version: submitted.version,
          ...(defaultMarkup !== undefined
            ? { default_markup: defaultMarkup }
            : {}),
          group_markups: Object.fromEntries(
            Array.from(groupMarkups, ([id, value]) => [id, value || '0'])
          ),
        },
        proof
      )
      return { submitted, version: result.version }
    },
    onSuccess: (receipt) => {
      if (!receipt) return
      setLocal(
        (current) =>
          current &&
          acceptRetailSave(current, receipt.submitted, receipt.version)
      )
    },
  })

  // A successful PUT can arrive before /self. Never rewind to that older snapshot.
  const draft =
    local &&
    (local.edits.size > 0 || save.isPending || local.version > saved.version)
      ? local
      : saved
  const dirty = draft.edits.size > 0
  useDraftNavigation(dirty || save.isPending)
  const valueFor = (id: string) =>
    draft.edits.get(id) ?? draft.saved.get(id) ?? ''
  const edit = (id: string, value: string) => {
    const edits = new Map(draft.edits)
    if (value === (draft.saved.get(id) ?? '')) edits.delete(id)
    else edits.set(id, value)
    setLocal({ ...draft, edits })
  }
  const defaultMarkup = valueFor('')
  const defaultValid = validRetailMarkup(defaultMarkup)
  const supply = Number(site.cost_factor)
  const supplyValid = Number.isFinite(supply) && supply > 0
  const closing = site.status === 'closing'
  const unavailable = !groups || siteQuery.isError
  const conflict =
    draft.version < saved.version ||
    (groups &&
      [...draft.edits.keys()].some(
        (id) => id && !groups.some((group) => group.id === id)
      ))
  const rows = groups?.map((group) => {
    const override = valueFor(group.id)
    const valid = !override || validRetailMarkup(override)
    const retail = Number(override || defaultMarkup)
    const effective = group.ratio * supply * retail
    const preview =
      supplyValid &&
      group.ratio >= 0 &&
      (override || defaultValid) &&
      Number.isFinite(effective)
        ? `${format(group.ratio)} × ${format(supply)} × ${format(retail)} = ${format(effective)}x`
        : t('Preview unavailable')
    return { ...group, override, valid, preview }
  })
  const canSave =
    dirty &&
    !closing &&
    !unavailable &&
    !conflict &&
    !save.isPending &&
    defaultValid &&
    rows?.every((row) => row.valid)
  const pending = pendingIncreases(site.prices)

  return (
    <div className='flex flex-col gap-5'>
      {closing && (
        <Alert>
          <AlertDescription>
            {t('Prices cannot be changed while the site is closing')}
          </AlertDescription>
        </Alert>
      )}
      {pending.length > 0 && (
        <Alert>
          <AlertDescription className='space-y-1'>
            <p className='font-medium'>
              {t('Previously scheduled price changes')}
            </p>
            <ul className='text-sm'>
              {pending.map((item) => {
                const group =
                  groups?.find((group) => group.id === item.group)?.name ??
                  item.group
                let label =
                  item.model || group || t('Site-wide retail multiplier')
                if (item.model && group) label = `${item.model} (${group})`
                return (
                  <li
                    key={`${item.model ?? ''}::${item.group}`}
                    data-testid='pending-increase'
                  >
                    {t('{{group}}: {{current}} → {{next}} from {{time}}', {
                      group: label,
                      current: item.current,
                      next:
                        Number(item.next) > 0
                          ? item.next
                          : t('Inherited price'),
                      time: formatTimestamp(item.at),
                    })}
                  </li>
                )
              })}
            </ul>
          </AlertDescription>
        </Alert>
      )}

      <SettingsSection
        title={t('Site retail multipliers')}
        description={t(
          'Set a default retail multiplier and optionally override it for individual billing groups. Unconfigured groups inherit the default.'
        )}
      >
        <form
          noValidate
          className='flex flex-col gap-5'
          onSubmit={(event) => {
            event.preventDefault()
            if (canSave) {
              save.mutate(draft, { onError: () => void siteQuery.refetch() })
            }
          }}
        >
          <div className='grid gap-4 sm:grid-cols-2'>
            <RetailField
              label={t('Default retail multiplier (1.0 to 10.0)')}
              placeholder='1.0'
              value={defaultMarkup}
              valid={defaultValid}
              disabled={closing}
              onChange={(value) => edit('', value)}
            >
              {t('Default is 1.0 (sell at your supply cost).')}
            </RetailField>
            <dl className='bg-muted flex flex-col justify-center gap-1 rounded-lg px-4 py-3'>
              <dt className='text-muted-foreground text-[13px]'>
                {t('Main Supply Discount')}
              </dt>
              <dd className='font-display text-xl font-semibold tabular-nums'>
                {supplyValid ? `${format(supply)}x` : t('Unavailable')}
              </dd>
            </dl>
          </div>
          <div className='border-border flex flex-col gap-1 border-t pt-5'>
            <h4 className='text-sm font-semibold'>
              {t('Billing-group overrides')}
            </h4>
            <p className='text-muted-foreground text-[13px]'>
              {t('Leave a group blank to inherit the default multiplier.')}
            </p>
            <p className='text-muted-foreground text-[13px]'>
              {t('Group ratio × Supply discount × Retail multiplier')}
            </p>
          </div>
          {unavailable && (
            <ErrorState
              className='min-h-24'
              title={t('Billing groups could not be loaded for this site.')}
              action={
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={siteQuery.isFetching}
                  onClick={() => void siteQuery.refetch()}
                >
                  {t('Retry')}
                </Button>
              }
            />
          )}
          {!unavailable && rows?.length === 0 && (
            <EmptyState
              className='min-h-24'
              title={t('No active billing groups')}
            />
          )}
          {rows && rows.length > 0 && (
            <div className='grid gap-x-4 gap-y-5 sm:grid-cols-2'>
              {rows.map((row) => (
                <RetailField
                  key={row.id}
                  label={row.name}
                  value={row.override}
                  placeholder={defaultValid ? defaultMarkup : ''}
                  valid={row.valid}
                  disabled={closing}
                  onChange={(value) => edit(row.id, value)}
                >
                  {!row.override && defaultValid && (
                    <p>
                      {t('Inherited from default: {{value}}x', {
                        value: defaultMarkup,
                      })}
                    </p>
                  )}
                  <p className='text-foreground wrap-anywhere'>{row.preview}</p>
                </RetailField>
              ))}
            </div>
          )}
          {conflict && !save.isPending && (
            <Alert>
              <AlertDescription>
                {t(
                  'Pricing has changed. Reload to discard this draft and review the latest prices.'
                )}
              </AlertDescription>
            </Alert>
          )}
          <div className='flex flex-wrap gap-2'>
            <Button type='submit' variant='brand' disabled={!canSave}>
              {t('Save prices')}
            </Button>
            {dirty && (
              <Button
                type='button'
                variant='outline'
                disabled={save.isPending}
                onClick={() =>
                  setLocal(
                    draft.version > saved.version
                      ? { ...draft, edits: new Map() }
                      : null
                  )
                }
              >
                {conflict ? t('Reload pricing') : t('Reset')}
              </Button>
            )}
          </div>
        </form>
      </SettingsSection>
      <PricingHistory />
    </div>
  )
}
