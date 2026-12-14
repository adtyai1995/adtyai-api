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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { LiveChatFields } from '@/components/settings/live-chat-fields'
import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import { BRAND_LIMITS } from '@/features/reseller/shared/brand-fields'
import { useBrandSupport } from '@/features/reseller/shared/use-brand-chat'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { handleServerError } from '@/lib/handle-server-error'
import { toSquareIconFile } from '@/lib/square-icon'

import { siteOwnerKeys, uploadLogo } from '../api'
import {
  isValidOptionalHttpUrl,
  isValidOptionalHttpsUrl,
} from '../lib/site-owner'
import { saveOwnerSettings } from '../lib/site-settings-cache'
import type { OwnerSite, SiteBrand } from '../types'

function BrandTextField(props: {
  fieldKey: keyof typeof BRAND_LIMITS
  label: string
  value: string
  multiline?: boolean
  extraHint?: string
  disabled: boolean
  onChange: (value: string) => void
}) {
  const { t } = useTranslation()
  const id = `brand-${props.fieldKey}`
  const isDocsUrlField = props.fieldKey === 'docs_url'
  const isUrlField = props.fieldKey === 'voucher_purchase_url' || isDocsUrlField
  const placeholder = isUrlField ? 'https://...' : undefined
  const isUrlInvalid = isDocsUrlField
    ? !isValidOptionalHttpsUrl(props.value)
    : isUrlField && !isValidOptionalHttpUrl(props.value)
  const inputProps = {
    id,
    maxLength: BRAND_LIMITS[props.fieldKey],
    value: props.value,
    placeholder,
    disabled: props.disabled,
    'aria-invalid': isUrlInvalid || undefined,
    onChange: (event: { target: { value: string } }) =>
      props.onChange(event.target.value),
  }

  return (
    <div className='space-y-2'>
      <Label htmlFor={id}>{props.label}</Label>
      {props.multiline ? (
        <Textarea {...inputProps} />
      ) : (
        <Input {...inputProps} />
      )}
      {isUrlInvalid ? (
        <p role='alert' className='text-destructive text-xs'>
          {isDocsUrlField
            ? t('Enter a valid https:// URL')
            : t('Enter a valid http:// or https:// URL')}
        </p>
      ) : (
        <p className='text-muted-foreground text-xs'>
          {props.extraHint ? `${props.extraHint} · ` : ''}
          {t('{{count}} / {{max}} characters', {
            count: [...props.value].length,
            max: BRAND_LIMITS[props.fieldKey],
          })}
        </p>
      )}
    </div>
  )
}

function BrandImageField(props: {
  fieldKey: 'logo_url' | 'favicon_url'
  label: string
  removeLabel: string
  imageUrl: string
  uploadDisabled: boolean
  removeDisabled: boolean
  onUpload: (file: File) => void
  onRemove: () => void
}) {
  const { t } = useTranslation()
  return (
    <div className='space-y-2'>
      <Label htmlFor={`brand-${props.fieldKey}`}>{props.label}</Label>
      <Input
        id={`brand-${props.fieldKey}`}
        type='file'
        accept='image/png,image/jpeg,image/webp'
        disabled={props.uploadDisabled}
        onChange={(event) => {
          const file = event.target.files?.[0]
          if (file) props.onUpload(file)
        }}
      />
      <p className='text-muted-foreground text-xs'>
        {t('PNG, JPEG or WebP, up to 200 KB. Save the brand to use it.')}
      </p>
      {props.imageUrl && (
        <div className='flex items-center gap-3'>
          <img
            src={props.imageUrl}
            alt={props.label}
            className='h-12 w-12 rounded border object-contain'
          />
          <Button
            type='button'
            size='sm'
            variant='outline'
            disabled={props.removeDisabled}
            onClick={props.onRemove}
          >
            {props.removeLabel}
          </Button>
        </div>
      )}
    </div>
  )
}

export function SiteBrandCard(props: { site: OwnerSite }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const active = props.site.status === 'active'
  const [brand, setBrand] = useState<SiteBrand>(props.site.brand)
  const [acknowledged, setAcknowledged] = useState<{
    previous: SiteBrand
    current: SiteBrand
  } | null>(null)
  const observed =
    acknowledged?.previous === props.site.brand
      ? acknowledged.current
      : props.site.brand
  const chat = useBrandSupport(observed, active)
  const edits = useRef<Partial<Record<keyof SiteBrand, number>>>({})
  const editBrand = (patch: Partial<SiteBrand>) => {
    for (const key of Object.keys(patch) as (keyof SiteBrand)[]) {
      edits.current[key] = (edits.current[key] ?? 0) + 1
    }
    setBrand((current) => ({ ...current, ...patch }))
  }
  const [baseline, setBaseline] = useState(props.site.brand)
  const changed = (Object.keys(brand) as (keyof SiteBrand)[]).filter(
    (key) => (brand[key] ?? '') !== (baseline[key] ?? '')
  )
  const conflicts = [
    ...changed.filter(
      (key) => baseline[key] !== observed[key] && brand[key] !== observed[key]
    ),
    ...chat.conflicts,
  ]
  const previousValues = { ...baseline, ...chat.expected }
  const hasChanges = changed.length > 0 || chat.dirty
  useDraftNavigation(hasChanges)
  useEffect(() => {
    if (!changed.length) {
      setBrand(observed)
      setBaseline(observed)
    }
  }, [observed, changed.length])

  const upload = useMutation({
    mutationFn: async (input: {
      key: 'logo_url' | 'favicon_url'
      file: File
    }) => {
      const url = await uploadLogo(input.file)
      // A logo doubles as the fallback tab icon: square it off when the site
      // owner has not uploaded a dedicated favicon yet. Failures here are
      // silent so the logo upload itself still succeeds.
      let faviconUrl: string | null = null
      if (input.key === 'logo_url' && !brand.favicon_url) {
        const squareFile = await toSquareIconFile(input.file)
        if (squareFile) {
          try {
            faviconUrl = await uploadLogo(squareFile)
          } catch {
            faviconUrl = null
          }
        }
      }
      return { key: input.key, url, faviconUrl }
    },
    onSuccess: ({ key, url, faviconUrl }) => {
      edits.current[key] = (edits.current[key] ?? 0) + 1
      if (faviconUrl) {
        edits.current.favicon_url = (edits.current.favicon_url ?? 0) + 1
      }
      setBrand((prev) => ({
        ...prev,
        [key]: url,
        ...(key === 'logo_url' && faviconUrl && !prev.favicon_url
          ? { favicon_url: faviconUrl }
          : {}),
      }))
    },
    onError: (error) => handleServerError(error),
  })

  const save = useMutation({
    mutationFn: (_submitted: typeof edits.current) =>
      saveOwnerSettings(
        queryClient,
        {
          brand: {
            ...Object.fromEntries(
              changed.map((key) => [key, brand[key] ?? ''])
            ),
            ...chat.patch,
          },
          expected_brand: {
            ...Object.fromEntries(
              changed.map((key) => [key, baseline[key] ?? ''])
            ),
            ...chat.expected,
          },
        },
        t
      ),
    onSuccess: (updated, submitted) => {
      setAcknowledged({ previous: props.site.brand, current: updated.brand })
      chat.reset()
      setBaseline(updated.brand)
      setBrand((current) => ({
        ...updated.brand,
        ...Object.fromEntries(
          (Object.keys(edits.current) as (keyof SiteBrand)[])
            .filter((key) => edits.current[key] !== submitted[key])
            .map((key) => [key, current[key]])
        ),
      }))
    },
    onError: (error) => {
      handleServerError(error)
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
    },
  })

  const brandFieldLabels: Record<keyof SiteBrand, string> = {
    name: t('Site name'),
    title: t('Website title'),
    notice: t('Announcement'),
    support_contact: t('Support contact'),
    chat_provider: t('Live chat provider'),
    salesmartly_project: t('SaleSmartly project ID'),
    tawk_property_id: t('Tawk.to property ID'),
    tawk_widget_id: t('Tawk.to widget ID'),
    wallet_notice: t('Wallet notice'),
    voucher_purchase_url: t('Voucher purchase link'),
    docs_url: t('Documentation link'),
    logo_url: t('Logo'),
    favicon_url: t('Favicon'),
  }
  const voucherUrlInvalid = !isValidOptionalHttpUrl(
    brand.voucher_purchase_url ?? ''
  )
  const docsUrlInvalid = !isValidOptionalHttpsUrl(brand.docs_url ?? '')
  const inputDisabled = !active || save.isPending

  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Brand')}</CardTitle>
      </CardHeader>
      <CardContent className='grid gap-4'>
        {conflicts.length > 0 && (
          <div role='alert'>
            {conflicts.map((key) => (
              <p key={key}>
                {brandFieldLabels[key] ?? key} · {t('Current value')}:{' '}
                {observed[key]} · {t('Previous value')}: {previousValues[key]}
              </p>
            ))}
            <Button
              type='button'
              variant='outline'
              disabled={inputDisabled}
              onClick={() => {
                setBrand({
                  ...observed,
                  ...Object.fromEntries(
                    changed.map((key) => [key, brand[key]])
                  ),
                })
                chat.keepChanges()
                setBaseline(observed)
              }}
            >
              {t('Keep my changes')}
            </Button>
          </div>
        )}
        <div className='grid gap-x-6 gap-y-4 lg:grid-cols-2'>
          <BrandTextField
            fieldKey='name'
            label={t('Site name')}
            value={brand.name ?? ''}
            disabled={inputDisabled}
            onChange={(value) => editBrand({ name: value })}
          />
          <BrandTextField
            fieldKey='title'
            label={t('Website title')}
            value={brand.title ?? ''}
            disabled={inputDisabled}
            onChange={(value) => editBrand({ title: value })}
          />
          <BrandTextField
            fieldKey='notice'
            label={t('Announcement')}
            value={brand.notice ?? ''}
            multiline
            disabled={inputDisabled}
            onChange={(value) => editBrand({ notice: value })}
          />
          <BrandTextField
            fieldKey='wallet_notice'
            label={t('Wallet notice')}
            value={brand.wallet_notice ?? ''}
            multiline
            extraHint={t('Displayed on the customer wallet page')}
            disabled={inputDisabled}
            onChange={(value) => editBrand({ wallet_notice: value })}
          />
          <BrandTextField
            fieldKey='voucher_purchase_url'
            label={t('Voucher purchase link')}
            value={brand.voucher_purchase_url ?? ''}
            extraHint={t(
              'External http(s) link where customers can buy redemption codes'
            )}
            disabled={inputDisabled}
            onChange={(value) => editBrand({ voucher_purchase_url: value })}
          />
          <BrandTextField
            fieldKey='docs_url'
            label={t('Documentation link')}
            value={brand.docs_url ?? ''}
            extraHint={t(
              'Optional external https:// documentation link (cannot point to a platform domain); leave empty to use the built-in same-domain /docs/ documentation'
            )}
            disabled={inputDisabled}
            onChange={(value) => editBrand({ docs_url: value })}
          />
          <BrandTextField
            fieldKey='support_contact'
            label={t('Support contact')}
            value={chat.contact}
            disabled={inputDisabled}
            onChange={chat.onContactChange}
          />
        </div>
        <div className='border-t pt-4'>
          <LiveChatFields
            value={chat.value}
            validation={chat.validation}
            disabled={inputDisabled}
            onChange={chat.onChange}
          />
        </div>
        <div className='grid gap-x-6 gap-y-4 border-t pt-4 lg:grid-cols-2'>
          <BrandImageField
            fieldKey='logo_url'
            label={t('Logo')}
            removeLabel={t('Remove logo')}
            imageUrl={brand.logo_url ?? ''}
            uploadDisabled={!active || upload.isPending}
            removeDisabled={!active || upload.isPending || save.isPending}
            onUpload={(file) => upload.mutate({ key: 'logo_url', file })}
            onRemove={() => editBrand({ logo_url: '' })}
          />
          <BrandImageField
            fieldKey='favicon_url'
            label={t('Favicon')}
            removeLabel={t('Remove favicon')}
            imageUrl={brand.favicon_url ?? ''}
            uploadDisabled={!active || upload.isPending}
            removeDisabled={!active || upload.isPending || save.isPending}
            onUpload={(file) => upload.mutate({ key: 'favicon_url', file })}
            onRemove={() => editBrand({ favicon_url: '' })}
          />
        </div>
        <p className='text-muted-foreground text-xs'>
          {t('Brand text is shown as plain text.')}
        </p>
        <div>
          <Button
            type='button'
            variant='brand'
            disabled={
              inputDisabled ||
              !hasChanges ||
              chat.invalid ||
              conflicts.length > 0 ||
              (changed.length > 0 && (voucherUrlInvalid || docsUrlInvalid))
            }
            onClick={() => save.mutate({ ...edits.current })}
          >
            {t('Save brand')}
          </Button>
        </div>
      </CardContent>
    </Card>
  )
}
