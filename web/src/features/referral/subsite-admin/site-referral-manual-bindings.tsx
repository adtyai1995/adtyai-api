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
import { ChevronDown, ChevronUp } from 'lucide-react'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { invalidateSidebarBadges } from '@/hooks/use-sidebar-badges'
import { siteOwnerKeys } from '@/lib/adty-query-keys'
import { formatTimestamp } from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { parsePositiveIntId } from '@/lib/url-validation'

import {
  bindOwnerSiteInvite,
  getOwnerSiteInvites,
  getOwnerSiteReferral,
} from './api'
import { formatSiteRate } from './site-referral-helpers'

export function SiteManualBindingsCard(props: {
  siteId?: number
  closing?: boolean
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const closing = Boolean(props.closing)
  const [open, setOpen] = useState(false)
  const [inviterId, setInviterId] = useState('')
  const [inviteeId, setInviteeId] = useState('')

  const rules = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-referral', {}),
    queryFn: getOwnerSiteReferral,
    enabled: open,
  })
  const invites = useAuthQuery({
    queryKey: siteOwnerKeys.list('site-invites', {}),
    queryFn: getOwnerSiteInvites,
    enabled: open,
  })

  const parsedInviterId = parsePositiveIntId(inviterId)
  const parsedInviteeId = parsePositiveIntId(inviteeId)
  const inviterInvalid = inviterId.trim() !== '' && parsedInviterId === null
  const inviteeInvalid = inviteeId.trim() !== '' && parsedInviteeId === null

  const bind = useMutation({
    mutationFn: async () => {
      if (parsedInviterId === null || parsedInviteeId === null) {
        throw new Error(t('Enter a valid positive integer ID'))
      }
      const proof = await verification.requestVerification({
        scope: 'site.owner.manage',
        context: { action: 'referral.config', target: props.siteId ?? 0 },
        title: t('Confirm it is you'),
        description: t(
          'Creating a manual invite binding requires a fresh verification.'
        ),
      })
      if (!proof?.proof_token) return false
      await bindOwnerSiteInvite(
        parsedInviterId,
        parsedInviteeId,
        proof.proof_token
      )
      return true
    },
    onSuccess: (submitted) => {
      if (!submitted) return
      setInviterId('')
      setInviteeId('')
      toast.success(t('Saved successfully'))
      void client.invalidateQueries({ queryKey: siteOwnerKeys.all })
      void invalidateSidebarBadges(client)
    },
    onError: (error) => handleServerError(error),
  })

  return (
    <Collapsible open={open} onOpenChange={setOpen}>
      <ContentSection
        className='border-border border-t pt-6'
        title={t('Manual invite binding')}
        description={t(
          'Manually bind an inviter and invitee on this site, or review existing one-level invite bindings.'
        )}
        actions={
          <CollapsibleTrigger
            render={<Button type='button' size='sm' variant='outline' />}
          >
            {open ? t('Collapse') : t('Expand')}
            {open ? (
              <ChevronUp className='size-4' aria-hidden='true' />
            ) : (
              <ChevronDown className='size-4' aria-hidden='true' />
            )}
          </CollapsibleTrigger>
        }
      >
        <CollapsibleContent className='flex flex-col gap-4 pt-2'>
          <form
            className='flex flex-wrap items-end gap-3'
            onSubmit={(event) => {
              event.preventDefault()
              if (
                closing ||
                bind.isPending ||
                !rules.data?.rate_configured ||
                parsedInviterId === null ||
                parsedInviteeId === null
              ) {
                return
              }
              bind.mutate()
            }}
          >
            <div className='flex min-w-40 flex-1 flex-col gap-1'>
              <Label htmlFor='site-inviter'>{t('Inviter')}</Label>
              <Input
                id='site-inviter'
                value={inviterId}
                inputMode='numeric'
                placeholder={t('User ID')}
                aria-invalid={inviterInvalid}
                disabled={closing}
                onChange={(event) => setInviterId(event.target.value)}
              />
            </div>
            <div className='flex min-w-40 flex-1 flex-col gap-1'>
              <Label htmlFor='site-invitee'>{t('Invitee')}</Label>
              <Input
                id='site-invitee'
                value={inviteeId}
                inputMode='numeric'
                placeholder={t('User ID')}
                aria-invalid={inviteeInvalid}
                disabled={closing}
                onChange={(event) => setInviteeId(event.target.value)}
              />
            </div>
            <Button
              type='submit'
              variant='outline'
              disabled={
                closing ||
                bind.isPending ||
                !rules.data?.rate_configured ||
                parsedInviterId === null ||
                parsedInviteeId === null
              }
            >
              {t('Bind invite')}
            </Button>
          </form>
          {rules.isSuccess && !rules.data.rate_configured && (
            <p className='text-muted-foreground text-xs'>
              {t('Set the invite rate first before enabling.')}
            </p>
          )}

          {invites.isPending && <LoadingState />}
          {invites.isError && (
            <ErrorState onRetry={() => void invites.refetch()} />
          )}
          {invites.isSuccess && (
            <StaticDataTable
              data={invites.data}
              getRowKey={(row) => String(row.id)}
              tableProps={{ 'aria-label': t('One-level invites') }}
              emptyContent={
                <EmptyState className='min-h-24' title={t('No invites yet')} />
              }
              columns={[
                {
                  id: 'inviter',
                  header: t('Inviter'),
                  cellClassName: 'tabular-nums',
                  cell: (row) =>
                    formatUserIdentity(row.inviter_id, row.inviter_username),
                },
                {
                  id: 'invitee',
                  header: t('Invitee'),
                  cellClassName: 'tabular-nums',
                  cell: (row) =>
                    formatUserIdentity(row.invitee_id, row.invitee_username),
                },
                {
                  id: 'rate',
                  header: t('Rate at binding'),
                  className: 'text-right',
                  cellClassName: 'text-right tabular-nums',
                  cell: (row) => formatSiteRate(row.rate),
                },
                {
                  id: 'created_at',
                  header: t('Created at'),
                  cell: (row) =>
                    row.created_at > 0 ? formatTimestamp(row.created_at) : '-',
                },
              ]}
            />
          )}
        </CollapsibleContent>
      </ContentSection>
      <SecureVerificationDialog {...verification.dialogProps} />
    </Collapsible>
  )
}
