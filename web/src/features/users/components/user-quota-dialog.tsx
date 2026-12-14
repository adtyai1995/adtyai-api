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
import { useQueryClient } from '@tanstack/react-query'
import { useCallback, useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { FieldError } from '@/components/ui/field'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import { Textarea } from '@/components/ui/textarea'
import { toIntlLocale } from '@/i18n/languages'
import { getCurrencyLabel } from '@/lib/currency'
import { handleServerError } from '@/lib/handle-server-error'
import { createIdempotencyKey } from '@/lib/idempotency'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { cn } from '@/lib/utils'

import { adjustUserQuota } from '../api'
import { formatUserQuota, parseUserQuotaAmount } from '../lib/quota'
import type { QuotaAdjustMode } from '../types'
import { useUsers } from './users-context'

interface UserQuotaDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  userId: number
  currentQuota: number
  currentLiveQuota?: number
  onSuccess: () => void
}

export function UserQuotaDialog(props: UserQuotaDialogProps) {
  const { t, i18n } = useTranslation()
  const locale = toIntlLocale(i18n.resolvedLanguage || i18n.language)
  const queryClient = useQueryClient()
  const { requestVerification, verificationActive } = useUsers()
  const [mode, setMode] = useState<QuotaAdjustMode>('add')
  const [amount, setAmount] = useState('')
  const [loading, setLoading] = useState(false)
  // adty task 7.2: bind one idempotency key to the full request signature so a
  // retry after a network failure cannot apply twice, while changing any field,
  // closing, switching target user, or receiving HTTP 409 rotates the key.
  const [reason, setReason] = useState('')
  const [orderRef, setOrderRef] = useState('')
  const [fundingSource, setFundingSource] = useState('')
  const [batchKind, setBatchKind] = useState('')
  const [batchSource, setBatchSource] = useState('')
  const intentRef = useRef<{ signature: string; key: string } | null>(null)

  const resetForm = useCallback(() => {
    setAmount('')
    setMode('add')
    setReason('')
    setOrderRef('')
    setFundingSource('')
    setBatchKind('')
    setBatchSource('')
    intentRef.current = null
  }, [])

  useEffect(() => {
    resetForm()
  }, [props.userId, resetForm])

  const handleOpenChange = (open: boolean) => {
    if (loading || verificationActive) return
    if (!open) {
      resetForm()
    }
    props.onOpenChange(open)
  }

  const reasonLength = [...reason.trim()].length
  const reasonValid = reasonLength > 0 && reasonLength <= 200

  const currencyLabel = getCurrencyLabel()

  const parsedQuota = parseUserQuotaAmount(amount)
  const quotaValue = parsedQuota ?? 0
  const overrideQuota = quotaValue
  const amountError =
    amount.trim() !== '' && parsedQuota === null
      ? t(
          'Enter a USD amount that converts to whole quota units (multiples of $0.000002).'
        )
      : ''
  const currentLiveQuota = props.currentLiveQuota ?? props.currentQuota
  const overrideLiveQuota =
    overrideQuota + (currentLiveQuota - props.currentQuota)
  const floorBlocked =
    (mode === 'override' && (overrideQuota < 0 || overrideLiveQuota < 0)) ||
    (mode === 'subtract' && currentLiveQuota - quotaValue < 0)
  const decreases =
    mode === 'subtract' ||
    (mode === 'override' && overrideQuota < props.currentQuota)
  const provenanceValid =
    orderRef.trim() !== '' &&
    orderRef.trim().length <= 64 &&
    (decreases
      ? batchKind !== '' && batchSource.trim() !== ''
      : fundingSource !== '')
  const noOpOverride =
    mode === 'override' && overrideQuota === props.currentQuota
  const amountValid =
    parsedQuota !== null &&
    (mode === 'override' ? !noOpOverride : quotaValue > 0)

  const getPreviewText = () => {
    if (floorBlocked) return t('Adjustment cannot make the balance negative')
    const current = currentLiveQuota
    const val = quotaValue
    const money = (quota: number) => formatUserQuota(quota, locale)
    switch (mode) {
      case 'add':
        return `${t('Current quota')}: ${money(current)}  +${money(val)} = ${money(current + val)}`
      case 'subtract':
        return `${t('Current quota')}: ${money(current)}  -${money(val)} = ${money(current - val)}`
      case 'override': {
        return `${t('Current quota')}: ${money(current)} → ${money(overrideLiveQuota)}`
      }
      default:
        return ''
    }
  }

  const handleConfirm = async () => {
    if (
      loading ||
      verificationActive ||
      !reasonValid ||
      floorBlocked ||
      !provenanceValid ||
      !amountValid
    ) {
      return
    }
    if (!amount && mode !== 'override') return
    if (quotaValue <= 0 && mode !== 'override') return

    setLoading(true)
    try {
      const value = mode === 'override' ? overrideQuota : quotaValue
      const resolvedValue = mode === 'override' ? value : Math.abs(value)
      const trimmedReason = reason.trim()
      const trimmedOrderRef = orderRef.trim()
      const resolvedFundingSource = decreases
        ? 'specified_batch'
        : fundingSource
      const resolvedBatchKind = decreases ? batchKind : ''
      const trimmedBatchSource = decreases ? batchSource.trim() : ''
      const signature = JSON.stringify({
        userId: props.userId,
        mode,
        amount: amount.trim(),
        value: resolvedValue,
        orderRef: trimmedOrderRef,
        batchKind: resolvedBatchKind,
        batchSource: trimmedBatchSource,
        fundingSource: resolvedFundingSource,
        reason: trimmedReason,
      })
      if (intentRef.current?.signature !== signature) {
        intentRef.current = {
          signature,
          key: createIdempotencyKey(),
        }
      }
      const idempotencyKey = intentRef.current.key

      const proof = await requestVerification({
        scope: 'admin.user.quota',
        context: {
          user_id: props.userId,
          mode,
          value: resolvedValue,
          idempotency_key: idempotencyKey,
        },
        title: t('Verify to adjust quota'),
        description: t(
          'Confirm your identity before adjusting this user quota.'
        ),
      })
      if (!proof?.proof_token) return
      const result = await adjustUserQuota(
        {
          id: props.userId,
          action: 'add_quota',
          mode,
          value: resolvedValue,
          reason: trimmedReason,
          idempotency_key: idempotencyKey,
          order_ref: trimmedOrderRef,
          funding_source: resolvedFundingSource,
          batch_kind: resolvedBatchKind,
          batch_source: trimmedBatchSource,
        },
        proof.proof_token
      )
      if (result.success) {
        await queryClient.invalidateQueries({
          queryKey: ['adty-ledger', props.userId],
        })
        toast.success(t('Quota adjusted successfully'))
        resetForm()
        props.onOpenChange(false)
        props.onSuccess()
      } else {
        if (getServerErrorStatus(result) === 409) {
          intentRef.current = null
        }
        handleServerError(result, t('Failed to adjust quota'))
      }
    } catch (e: unknown) {
      if (getServerErrorStatus(e) === 409) {
        intentRef.current = null
      }
      handleServerError(e, t('Failed to adjust quota'))
    } finally {
      setLoading(false)
    }
  }

  const handleCancel = () => {
    handleOpenChange(false)
  }

  const placeholder = t('Enter amount in {{currency}}', {
    currency: currencyLabel,
  })

  return (
    <Dialog
      open={props.open && !verificationActive}
      onOpenChange={handleOpenChange}
      title={t('Adjust Quota')}
      description={t('Select an operation mode and enter the amount')}
      contentHeight='auto'
      bodyClassName='space-y-4'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            disabled={loading || verificationActive}
            onClick={handleCancel}
          >
            {t('Cancel')}
          </Button>
          <Button
            type='button'
            variant='brand'
            onClick={handleConfirm}
            disabled={
              loading ||
              verificationActive ||
              !reasonValid ||
              floorBlocked ||
              !provenanceValid ||
              !amountValid
            }
          >
            {loading ? t('Processing...') : t('Confirm')}
          </Button>
        </>
      }
    >
      <div className='space-y-4'>
        <div className='text-muted-foreground text-sm'>{getPreviewText()}</div>

        <div className='space-y-2'>
          <Label>{t('Mode')}</Label>
          <div className='flex gap-1'>
            {(['add', 'subtract', 'override'] as const).map((m) => (
              <Button
                key={m}
                type='button'
                variant='outline'
                size='sm'
                className={cn(
                  mode === m &&
                    'bg-primary text-primary-foreground hover:bg-primary/90 hover:text-primary-foreground'
                )}
                onClick={() => {
                  if (mode !== m) {
                    setMode(m)
                    setAmount('')
                    setFundingSource('')
                    setBatchKind('')
                    setBatchSource('')
                  }
                }}
              >
                {m === 'add' && t('Add')}
                {!(m === 'add') && m === 'subtract' && t('Subtract')}
                {!(m === 'add') && !(m === 'subtract') && t('Override')}
              </Button>
            ))}
          </div>
        </div>

        <div className='space-y-2'>
          <Label htmlFor='quota-amount'>
            {t('Amount')} ({currencyLabel})
          </Label>
          <Input
            id='quota-amount'
            type='number'
            step={0.000001}
            min={0}
            placeholder={placeholder}
            value={amount}
            aria-invalid={amountError !== '' || undefined}
            aria-describedby={amountError ? 'quota-amount-error' : undefined}
            onChange={(e) => {
              setAmount(e.target.value)
            }}
            onKeyDown={(e) => {
              if (e.key === 'Enter') handleConfirm()
            }}
          />
          {amountError && (
            <FieldError id='quota-amount-error'>{amountError}</FieldError>
          )}
        </div>

        <div className='space-y-2'>
          <Label htmlFor='quota-order-ref'>{t('Original order')}</Label>
          <Input
            id='quota-order-ref'
            value={orderRef}
            maxLength={64}
            disabled={loading}
            onChange={(event) => setOrderRef(event.target.value)}
          />
        </div>
        {decreases ? (
          <>
            <div className='space-y-2'>
              <Label htmlFor='quota-batch-kind'>{t('Batch kind')}</Label>
              <NativeSelect
                id='quota-batch-kind'
                className='w-full'
                value={batchKind}
                disabled={loading}
                onChange={(event) => setBatchKind(event.target.value)}
              >
                <NativeSelectOption value=''>
                  {t('Batch kind')}
                </NativeSelectOption>
                <NativeSelectOption value='principal'>
                  {t('Principal')}
                </NativeSelectOption>
                <NativeSelectOption value='bonus'>
                  {t('Permanent gift')}
                </NativeSelectOption>
              </NativeSelect>
            </div>
            <div className='space-y-2'>
              <Label htmlFor='quota-batch-source'>{t('Batch source')}</Label>
              <Input
                id='quota-batch-source'
                value={batchSource}
                maxLength={64}
                disabled={loading}
                onChange={(event) => setBatchSource(event.target.value)}
              />
            </div>
          </>
        ) : (
          <div className='space-y-2'>
            <Label htmlFor='quota-funding-source'>{t('Funding source')}</Label>
            <NativeSelect
              id='quota-funding-source'
              className='w-full'
              value={fundingSource}
              disabled={loading}
              onChange={(event) => setFundingSource(event.target.value)}
            >
              <NativeSelectOption value=''>
                {t('Funding source')}
              </NativeSelectOption>
              <NativeSelectOption value='platform_correction'>
                {t('Platform correction')}
              </NativeSelectOption>
              <NativeSelectOption value='site_earnings'>
                {t('Earnings wallet')}
              </NativeSelectOption>
              <NativeSelectOption value='site_margin'>
                {t('Margin wallet')}
              </NativeSelectOption>
            </NativeSelect>
          </div>
        )}
        <div className='space-y-2'>
          <Label htmlFor='quota-reason'>{t('Reason (admins only)')}</Label>
          <Textarea
            id='quota-reason'
            value={reason}
            maxLength={200}
            aria-invalid={reason !== '' && !reasonValid}
            onChange={(e) => setReason(e.target.value)}
          />
          <p className='text-muted-foreground text-xs'>
            {t('{{count}}/200, not shown to the user', { count: reasonLength })}
          </p>
        </div>
      </div>
    </Dialog>
  )
}
