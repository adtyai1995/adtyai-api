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
import { useEffect, useId, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Dialog } from '@/components/dialog'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  domainCleanupLabel,
  isDomainCleanupPending,
} from '@/features/reseller/shared/domain-helpers'
import { formatShanghaiUnix } from '@/lib/dayjs'
import { handleServerError } from '@/lib/handle-server-error'
import { ROLE } from '@/lib/roles'
import { useAuthStore } from '@/stores/auth-store'

import { setSiteStatus, siteAdminKeys, type AdminSiteDomain } from '../api'
import type { AdminSite } from '../types'

const MIN_CLOSE_NOTICE_SECONDS = 7 * 24 * 60 * 60

function parseShanghaiDateTimeLocal(raw: string): number {
  const trimmed = raw.trim()
  if (!trimmed) return Number.NaN
  let normalized = trimmed
  if (/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/.test(trimmed)) {
    normalized = `${trimmed}:00+08:00`
  } else if (/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}$/.test(trimmed)) {
    normalized = `${trimmed}+08:00`
  }
  const ms = Date.parse(normalized)
  return Number.isFinite(ms) ? Math.floor(ms / 1000) : Number.NaN
}

/**
 * Close a site (task 11.1, 11.9). Root confirms the close; customers are
 * inherited by the main site only. There is no option to divert them to
 * another site.
 */
export function CloseSiteDialog(props: {
  domains: AdminSiteDomain[]
  site: AdminSite
  open: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const canClose = useAuthStore(
    (state) => state.auth.user?.role === ROLE.SUPER_ADMIN
  )
  const id = useId()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const [immediate, setImmediate] = useState(false)
  const [reason, setReason] = useState('')

  const revising = props.site.status === 'closing'
  const [deadline, setDeadline] = useState('')
  useEffect(() => {
    if (!props.open) {
      setImmediate(false)
      setReason('')
      setDeadline('')
    } else if (
      revising &&
      props.site.close_execute_at &&
      props.site.close_execute_at > 0
    ) {
      setDeadline(
        formatShanghaiUnix(props.site.close_execute_at, 'YYYY-MM-DDTHH:mm')
      )
    }
  }, [props.open, props.site.id, props.site.close_execute_at, revising])
  const executeAt = parseShanghaiDateTimeLocal(deadline)
  const minimumExecuteAt = () =>
    Math.floor(Date.now() / 1000) + MIN_CLOSE_NOTICE_SECONDS
  const scheduling = revising && !immediate
  const executeAtValid = executeAt >= minimumExecuteAt()
  const close = useMutation({
    mutationFn: async () => {
      if (useAuthStore.getState().auth.user?.role !== ROLE.SUPER_ADMIN) {
        throw new Error(t('No permission to perform this action'))
      }
      if (scheduling && !Number.isFinite(executeAt)) {
        throw new Error(t('Enter a valid future closing time'))
      }
      if (scheduling && executeAt < minimumExecuteAt()) {
        throw new Error(t('Rescheduling requires at least 7 days of notice.'))
      }
      const proof = await verification.requestVerification({
        scope: 'adty.admin.site.lifecycle',
        context: { site_id: props.site.id, action: 'close' },
        title: t('Confirm it is you'),
        description: t(
          'Closing a reseller site requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return null
      if (scheduling && executeAt < minimumExecuteAt()) {
        throw new Error(t('Rescheduling requires at least 7 days of notice.'))
      }
      return setSiteStatus(
        props.site.id,
        {
          status: 'closed',
          transfer_to: 0,
          claw_back: false,
          immediate,
          ...(scheduling
            ? {
                execute_at: executeAt,
                expected_execute_at: props.site.close_execute_at,
              }
            : {}),
          reason: reason.trim(),
        },
        proof.proof_token
      ).finally(() => {
        // Scheduling commits before an immediate close checks its blockers.
        // Even a failed PUT can leave the site in the notice period.
        void queryClient.invalidateQueries({ queryKey: siteAdminKeys.all })
      })
    },
    onSuccess: (updated) => {
      if (!updated) return
      toast.success(
        updated.status === 'closed'
          ? t('Site closed')
          : t('Site closing scheduled')
      )
      props.onOpenChange(false)
    },
    onError: (err) => handleServerError(err),
  })

  const domainAction = (domain: AdminSiteDomain) => {
    if (isDomainCleanupPending(domain)) return domainCleanupLabel(t, domain)
    if (domain.close_action === 'redirect_only') {
      return t('Redirect to main site')
    }
    if (domain.role === 'base_url') return t('API access ends')
    return t('Domain removal')
  }
  if (!canClose) return null

  return (
    <>
      <Dialog
        open={props.open && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (close.isPending || verification.isActive) return
          props.onOpenChange(nextOpen)
        }}
        title={
          revising
            ? t('Reschedule closure')
            : t('Close {{site}}', { site: props.site.host })
        }
        description={t(
          'Customers move to the main site. Retained website domains redirect there. API domains stop accepting requests and enter cleanup. Closing the site preserves its earnings.'
        )}
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={close.isPending || verification.isActive}
              onClick={() => {
                if (close.isPending || verification.isActive) return
                props.onOpenChange(false)
              }}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              variant='destructive'
              disabled={
                close.isPending ||
                verification.isActive ||
                reason.trim() === '' ||
                (scheduling && !executeAtValid)
              }
              onClick={() => close.mutate()}
            >
              {scheduling ? t('Reschedule closure') : t('Close site')}
            </Button>
          </>
        }
      >
        <div className='flex flex-col gap-4'>
          <p className='text-muted-foreground text-sm'>
            {t(
              'All customers of this site will be inherited by the main site.'
            )}
          </p>
          <ul className='space-y-1 text-sm'>
            {!props.domains.some(
              (domain) => domain.hostname === props.site.host
            ) && (
              <li>
                {props.site.host} · {t('Redirect to main site')}
              </li>
            )}
            {props.domains
              .filter((domain) => domain.status !== 'removed')
              .map((domain) => (
                <li key={domain.id}>
                  {domain.hostname} · {domainAction(domain)}
                </li>
              ))}
          </ul>
          <div className='flex items-center gap-2'>
            <Checkbox
              id={`${id}-now`}
              checked={immediate}
              onCheckedChange={(value) => setImmediate(value === true)}
            />
            <Label htmlFor={`${id}-now`}>
              {t('Close now without the notice period')}
            </Label>
          </div>
          {scheduling && (
            <div className='space-y-1'>
              <Label htmlFor={`${id}-deadline`}>{t('Closes on')}</Label>
              <Input
                id={`${id}-deadline`}
                type='datetime-local'
                value={deadline}
                min={formatShanghaiUnix(
                  Math.ceil(minimumExecuteAt() / 60) * 60,
                  'YYYY-MM-DDTHH:mm'
                )}
                aria-describedby={`${id}-notice`}
                aria-invalid={Boolean(deadline) && !executeAtValid}
                onChange={(event) => setDeadline(event.target.value)}
              />
              <p id={`${id}-notice`} className='text-muted-foreground text-xs'>
                {t('Rescheduling requires at least 7 days of notice.')}
              </p>
            </div>
          )}
          <div className='space-y-1'>
            <Label htmlFor={`${id}-reason`}>{t('Reason')}</Label>
            <Textarea
              id={`${id}-reason`}
              rows={3}
              value={reason}
              onChange={(event) => setReason(event.target.value)}
            />
          </div>
        </div>
      </Dialog>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}
