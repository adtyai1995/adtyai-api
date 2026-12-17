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
import { zodResolver } from '@hookform/resolvers/zod'
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useEffect, useId, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'
import { z } from 'zod'

import { Dialog } from '@/components/dialog'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Form,
  FormControl,
  FormField,
  FormItem,
  FormLabel,
  FormMessage,
} from '@/components/ui/form'
import { Input } from '@/components/ui/input'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { formatShanghaiUnix } from '@/lib/dayjs'
import { handleServerError } from '@/lib/handle-server-error'
import { formatUsdUnits, parseUsdUnits } from '@/lib/money-bigint'
import { ROLE } from '@/lib/roles'
import { getServerErrorStatus } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import {
  getAdminSiteDebt,
  recordAdminSiteDebtRepayment,
  siteAdminKeys,
  type SiteDebtRepaymentRequest,
} from '../api'
import { useClosedSiteDebtIntent } from '../lib/closed-site-debt-intent'
import type { SiteStatus } from '../types'

const receiptSchema = z.object({
  proof: z.string().trim().min(1, 'Payment evidence is required').max(1024),
  reason: z.string().trim().min(1, 'Reason is required').max(200),
  amounts: z.record(z.string(), z.string()),
})
type ReceiptForm = z.infer<typeof receiptSchema>

/** Root records a verified offline receipt against original closed-site debt. */
export function ClosedSiteDebtPanel(props: {
  siteId: number
  siteStatus?: SiteStatus
}) {
  const root = useAuthStore((s) => s.auth.user?.role === ROLE.SUPER_ADMIN)
  const userId = useAuthStore((s) => s.auth.user?.id)
  if (!root || props.siteStatus !== 'closed') return null
  return (
    <ClosedSiteDebtContents
      key={`${userId}:${props.siteId}`}
      siteId={props.siteId}
    />
  )
}

function ClosedSiteDebtContents(props: { siteId: number }) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const intent = useClosedSiteDebtIntent(props.siteId)
  const formId = useId()
  const [open, setOpen] = useState(false)
  const [pending, setPending] = useState<SiteDebtRepaymentRequest | null>(null)
  const [unknown, setUnknown] = useState(Boolean(intent.saved))
  const form = useForm<ReceiptForm>({
    resolver: zodResolver(receiptSchema),
    defaultValues: { proof: '', reason: '', amounts: {} },
  })
  const debt = useAuthQuery({
    queryKey: siteAdminKeys.list('debt-repayments', {
      siteId: props.siteId,
      key: intent.saved?.key,
    }),
    queryFn: () => getAdminSiteDebt(props.siteId, intent.saved?.key),
  })
  useEffect(() => {
    if (intent.saved && debt.data?.requested_repayment) {
      intent.clear(intent.saved.key)
      setUnknown(false)
      setPending(null)
      setOpen(false)
      form.reset({ proof: '', reason: '', amounts: {} })
      toast.success(t('Previous repayment is recorded'))
    }
  }, [debt.data?.requested_repayment, form, intent, t])
  const offsets = debt.data?.offsets ?? []
  const total = Object.values(form.watch('amounts')).reduce(
    (sum, value) =>
      sum + (parseUsdUnits(value, { allowNegative: false }) ?? 0n),
    0n
  )
  const write = useMutation({
    mutationFn: async (request: SiteDebtRepaymentRequest) => {
      if (
        useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN ||
        !useAuthStore.getState().auth.user?.id
      ) {
        throw new Error(t('No permission to perform this action'))
      }
      let proof
      try {
        proof = await verification.requestVerification({
          scope: 'adty.admin.site_debt_repayment',
          context: { site_id: props.siteId, ...request },
          title: t('Confirm repayment'),
          description: t(
            'Confirm repayment of {{amount}} USD. Original debts: {{debts}}. Payment evidence: {{proof}}. Reason: {{reason}}.',
            {
              amount: formatUsdUnits(
                request.allocations.reduce(
                  (sum, row) => sum + (parseUsdUnits(row.amount_usd) ?? 0n),
                  0n
                )
              ),
              debts: request.allocations
                .map((row) => `#${row.offset_id}: ${row.amount_usd} USD`)
                .join('; '),
              proof: request.proof,
              reason: request.reason,
            }
          ),
        })
      } catch (error) {
        if (!unknown) intent.clear(request.idempotency_key)
        throw error
      }
      if (!proof?.proof_token) {
        if (!unknown) intent.clear(request.idempotency_key)
        return false
      }
      // Retain the complete request before sending. An unknown commit must reuse it.
      setPending(request)
      try {
        await recordAdminSiteDebtRepayment(
          props.siteId,
          request,
          proof.proof_token
        )
      } catch (error) {
        const status = getServerErrorStatus(error)
        if (!unknown && status && status >= 400 && status < 500) {
          intent.clear(request.idempotency_key)
          setPending(null)
          setUnknown(false)
          void client.invalidateQueries({ queryKey: siteAdminKeys.all })
        } else setUnknown(true)
        throw error
      }
      return true
    },
    onSuccess: (recorded) => {
      if (!recorded) return
      if (intent.saved) intent.clear(intent.saved.key)
      setPending(null)
      setUnknown(false)
      setOpen(false)
      form.reset({ proof: '', reason: '', amounts: {} })
      toast.success(t('Repayment recorded'))
      void client.invalidateQueries({ queryKey: siteAdminKeys.all })
    },
    onError: (error) => {
      handleServerError(error)
    },
  })
  const submit = form.handleSubmit(async (values) => {
    if (pending) {
      write.mutate(pending)
      return
    }
    const allocations: SiteDebtRepaymentRequest['allocations'] = []
    let invalid = false
    for (const offset of offsets) {
      const raw = values.amounts[String(offset.id)]?.trim()
      if (!raw) continue
      const amount = parseUsdUnits(raw, {
        allowNegative: false,
        maxDecimals: 8,
      })
      const outstanding = parseUsdUnits(offset.pending_negative_usd)
      if (amount === null || amount <= 0n || raw.length > 21) {
        form.setError(`amounts.${offset.id}`, {
          message: 'Enter a positive USD amount',
        })
        invalid = true
      } else if (outstanding === null || amount > outstanding) {
        form.setError(`amounts.${offset.id}`, {
          message: 'Repayment exceeds the outstanding debt',
        })
        invalid = true
      } else {
        allocations.push({
          offset_id: offset.id,
          amount_usd: formatUsdUnits(amount),
        })
      }
    }
    if (invalid) return
    if (allocations.length === 0) {
      form.setError('root', { message: 'Select at least one debt to repay' })
      return
    }
    allocations.sort((a, b) => a.offset_id - b.offset_id)
    const body = { proof: values.proof, reason: values.reason, allocations }
    try {
      const key = await intent.prepare(body)
      write.mutate({ ...body, idempotency_key: key })
    } catch (error) {
      form.setError('root', {
        message:
          error instanceof Error ? error.message : 'Please try again later',
      })
    }
  })
  const locked = write.isPending || pending !== null
  return (
    <ContentSection
      title={t('Closed-site debt')}
      description={t(
        'Record verified offline payments against original debts after earnings and margin are exhausted. Settlement holds remain in effect.'
      )}
    >
      {debt.isPending && <LoadingState />}
      {debt.isError && <ErrorState onRetry={() => void debt.refetch()} />}
      {debt.isSuccess && (
        <>
          {offsets.length === 0 && (
            <EmptyState title={t('No outstanding debt')} className='min-h-24' />
          )}
          {(offsets.length > 0 || pending || intent.saved) && (
            <Button
              type='button'
              variant='outline'
              onClick={() => setOpen(true)}
            >
              {t('Record offline repayment')}
            </Button>
          )}
          {(debt.data.repayments ?? []).map((row) => (
            <div
              key={row.id}
              className='border-border flex flex-wrap gap-x-6 gap-y-1 border-b py-3 text-sm'
            >
              <span className='tabular-nums'>{row.amount_usd} USD</span>
              <span className='min-w-0 break-all'>{row.proof}</span>
              <span className='text-muted-foreground min-w-0 break-words'>
                {row.reason}
              </span>
              <time className='text-muted-foreground'>
                {formatShanghaiUnix(row.created_at)}
              </time>
            </div>
          ))}
        </>
      )}
      <Dialog
        open={open && !verification.isActive}
        keepMounted={verification.isActive}
        onOpenChange={(next) => {
          if (!write.isPending && !verification.isActive) setOpen(next)
        }}
        title={t('Record offline repayment')}
        description={t(
          'Use a real payment receipt and allocate only the amount received to each original debt.'
        )}
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={write.isPending}
              onClick={() => setOpen(false)}
            >
              {t('Cancel')}
            </Button>
            <Button type='submit' form={formId} disabled={write.isPending}>
              {unknown ? t('Retry repayment') : t('Record repayment')}
            </Button>
          </>
        }
      >
        <Form {...form}>
          <form id={formId} onSubmit={submit} className='space-y-4'>
            {unknown && (
              <p role='alert' className='text-destructive text-sm'>
                {t(
                  'The repayment result is unknown. Retry the same request before recording another payment.'
                )}
              </p>
            )}
            {intent.saved && (
              <p className='text-muted-foreground text-xs break-all'>
                {t('Request number')}: {intent.saved.key}
              </p>
            )}
            {offsets.map((offset) => (
              <FormField
                key={offset.id}
                control={form.control}
                name={`amounts.${offset.id}`}
                render={({ field }) => (
                  <FormItem>
                    <FormLabel>
                      {t('Repayment for debt #{{id}} (USD)', { id: offset.id })}
                    </FormLabel>
                    <p className='text-muted-foreground text-xs'>
                      {t('Outstanding')}: {offset.pending_negative_usd} USD ·{' '}
                      {offset.scope === 'site_partner'
                        ? t('Partner commission')
                        : t('Site earnings')}
                    </p>
                    <FormControl>
                      <Input
                        {...field}
                        value={field.value ?? ''}
                        inputMode='decimal'
                        maxLength={21}
                        disabled={locked}
                        className='w-44'
                      />
                    </FormControl>
                    <FormMessage />
                  </FormItem>
                )}
              />
            ))}
            <FormField
              control={form.control}
              name='proof'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Payment evidence')}</FormLabel>
                  <FormControl>
                    <Input
                      {...field}
                      maxLength={1024}
                      disabled={locked}
                      autoComplete='off'
                    />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <FormField
              control={form.control}
              name='reason'
              render={({ field }) => (
                <FormItem>
                  <FormLabel>{t('Reason')}</FormLabel>
                  <FormControl>
                    <Input {...field} maxLength={200} disabled={locked} />
                  </FormControl>
                  <FormMessage />
                </FormItem>
              )}
            />
            <p className='text-sm tabular-nums'>
              {t('Total repayment')}: {formatUsdUnits(total)} USD
            </p>
            {form.formState.errors.root?.message && (
              <p role='alert' className='text-destructive text-sm'>
                {t(form.formState.errors.root.message)}
              </p>
            )}
          </form>
        </Form>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </ContentSection>
  )
}
