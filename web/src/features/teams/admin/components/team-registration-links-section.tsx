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
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { StaticDataTable } from '@/components/data-table/static/static-data-table'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { LoadingState } from '@/components/loading-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { StatusBadge } from '@/components/status-badge'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  issueTeamRegistration,
  listTeamRegistrations,
  revokeTeamRegistration,
  teamRegistrationUrl,
  TEAM_REGISTRATION_MAX_TTL_HOURS,
  type TeamRegistrationActor,
  type TeamRegistrationView,
} from '@/features/teams/registration/api'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { formatTimestamp } from '@/lib/format'
import { createIdempotencyKey } from '@/lib/idempotency'
import { getServerErrorMessage } from '@/lib/server-error-message'

const statusLabel: Record<string, string> = {
  outstanding: 'Outstanding',
  expired: 'Expired',
  used: 'Used',
  revoked: 'Revoked',
}

function registrationStatusVariant(status: string) {
  if (status === 'outstanding' || status === 'active') return 'info' as const
  if (status === 'used') return 'success' as const
  if (status === 'expired') return 'warning' as const
  if (status === 'revoked') return 'danger' as const
  return 'neutral' as const
}

function ttlSecondsFromHours(value: string): number | null {
  const hours = Number(value)
  if (
    !Number.isFinite(hours) ||
    hours <= 0 ||
    hours > TEAM_REGISTRATION_MAX_TTL_HOURS
  ) {
    return null
  }
  return Math.round(hours * 3600)
}

/**
 * Console-styled team registration links section for both Root (/admin-teams)
 * and site owners (/site-owner/teams).
 */
export function TeamRegistrationLinksSection(props: {
  actor: TeamRegistrationActor
  siteId?: number
  closing?: boolean
  publicOrigin?: string
}) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()
  const closing = Boolean(props.closing)
  const linkOrigin =
    props.publicOrigin?.trim().replace(/\/+$/, '') || window.location.origin
  const queryKey = ['adty-team-registrations', props.actor] as const
  const links = useAuthQuery({
    queryKey,
    queryFn: () => listTeamRegistrations(props.actor),
  })
  const [ttlHours, setTtlHours] = useState('24')
  const [issuedUrl, setIssuedUrl] = useState('')
  const [replayedNotice, setReplayedNotice] = useState('')
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)
  const issueAttemptRef = useRef<{ signature: string; key: string } | null>(
    null
  )

  const refresh = () => void queryClient.invalidateQueries({ queryKey })

  const issue = async () => {
    if (closing) return
    const ttlSeconds = ttlSecondsFromHours(ttlHours)
    if (ttlSeconds == null) {
      setError(t('Invalid parameters'))
      return
    }
    const signature = `${props.actor}:${ttlSeconds}`
    if (issueAttemptRef.current?.signature !== signature) {
      issueAttemptRef.current = {
        signature,
        key: createIdempotencyKey('team-reg'),
      }
    }
    const idempotencyKey = issueAttemptRef.current.key
    setPending(true)
    setError('')
    setReplayedNotice('')
    try {
      const proof =
        props.actor === 'root'
          ? await verification.requestVerification({
              scope: 'adty.admin.pricing_policy',
              context: { action: 'team_registration_create' },
              title: t('Confirm it is you'),
              description: t(
                'Issuing a team registration link requires a fresh verification.'
              ),
            })
          : await verification.requestVerification({
              scope: 'site.owner.manage',
              context: { action: 'team.manage', target: props.siteId ?? 0 },
              title: t('Confirm it is you'),
              description: t(
                'Issuing a team registration link requires a fresh verification.'
              ),
            })
      if (!proof?.proof_token) return
      const issued = await issueTeamRegistration(
        props.actor,
        ttlSeconds,
        idempotencyKey,
        proof.proof_token
      )
      issueAttemptRef.current = null
      if (issued.replayed && !issued.code) {
        setIssuedUrl('')
        setReplayedNotice(
          t(
            'This registration link was already created. The plaintext link is shown only once; if you did not copy it, revoke it in the list below and issue a new one.'
          )
        )
      } else {
        setIssuedUrl(teamRegistrationUrl(issued.code, linkOrigin))
      }
      refresh()
    } catch (cause) {
      setError(t(getServerErrorMessage(cause, t('Failed to save'))))
    } finally {
      setPending(false)
    }
  }

  const revoke = async (id: number) => {
    if (closing) return
    setPending(true)
    setError('')
    try {
      const proof =
        props.actor === 'root'
          ? await verification.requestVerification({
              scope: 'adty.admin.pricing_policy',
              context: { action: 'team_registration_revoke', target_id: id },
              title: t('Confirm it is you'),
              description: t(
                'Revoking a team registration link requires a fresh verification.'
              ),
            })
          : await verification.requestVerification({
              scope: 'site.owner.manage',
              context: { action: 'team.manage', target: props.siteId ?? 0 },
              title: t('Confirm it is you'),
              description: t(
                'Revoking a team registration link requires a fresh verification.'
              ),
            })
      if (!proof?.proof_token) return
      await revokeTeamRegistration(props.actor, id, proof.proof_token)
      refresh()
    } catch (cause) {
      setError(t(getServerErrorMessage(cause, t('Failed to save'))))
    } finally {
      setPending(false)
    }
  }

  const rows: TeamRegistrationView[] = Array.isArray(links.data)
    ? links.data
    : []

  const tableSection = (
    <ContentSection title={t('Team registration links')}>
      {links.isPending && <LoadingState />}
      {links.isError && <ErrorState onRetry={() => void links.refetch()} />}
      {links.isSuccess && (
        <StaticDataTable
          tableProps={{ 'aria-label': t('Team registration') }}
          data={rows}
          getRowKey={(row) => String(row.id)}
          emptyContent={
            <EmptyState
              className='min-h-24'
              title={t('No registration links yet')}
            />
          }
          columns={[
            {
              id: 'id',
              header: t('ID'),
              cellClassName: 'font-mono text-xs tabular-nums',
              cell: (row) => `#${row.id}`,
            },
            {
              id: 'status',
              header: t('Status'),
              cell: (row) => (
                <StatusBadge
                  label={t(statusLabel[row.status] ?? row.status)}
                  variant={registrationStatusVariant(row.status)}
                  copyable={false}
                />
              ),
            },
            {
              id: 'expires_at',
              header: t('Validity'),
              cellClassName: 'tabular-nums whitespace-nowrap',
              cell: (row) =>
                row.expires_at ? formatTimestamp(row.expires_at) : '—',
            },
            {
              id: 'actions',
              header: t('Actions'),
              className: 'text-right',
              cellClassName: 'text-right',
              cell: (row) =>
                row.status === 'outstanding' ? (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={closing || pending}
                    onClick={() => void revoke(row.id)}
                  >
                    {t('Revoke registration link')}
                  </Button>
                ) : (
                  <span className='text-muted-foreground'>—</span>
                ),
            },
          ]}
        />
      )}
    </ContentSection>
  )

  return (
    <div className='flex flex-col gap-8'>
      <SettingsSection
        title={t('Team registration')}
        description={t(
          'Issue a team registration link so the recipient can set a username, password, and team name.'
        )}
      >
        <div className='flex flex-col gap-4'>
          <div className='flex flex-wrap items-end gap-3'>
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor={`team-registration-ttl-${props.actor}`}>
                {t('Validity (hours)')}
              </Label>
              <Input
                id={`team-registration-ttl-${props.actor}`}
                className='w-36'
                disabled={closing || pending}
                value={ttlHours}
                inputMode='decimal'
                autoComplete='off'
                onChange={(event) => {
                  setTtlHours(event.target.value)
                  issueAttemptRef.current = null
                  setReplayedNotice('')
                }}
              />
            </div>
            <Button
              type='button'
              variant='brand'
              disabled={closing || pending}
              onClick={() => void issue()}
            >
              {t('Issue registration link')}
            </Button>
          </div>
          {issuedUrl && (
            <div className='bg-muted/40 flex max-w-2xl flex-col gap-2 rounded-[10px] px-4 py-3 text-sm'>
              <p className='font-mono text-xs break-all'>
                {t('Registration link')}: {issuedUrl}
              </p>
              <div className='flex flex-wrap items-center gap-3'>
                <CopyButton
                  value={issuedUrl}
                  variant='outline'
                  size='sm'
                  tooltip={t('Copy link')}
                  aria-label={t('Copy link')}
                >
                  {t('Copy link')}
                </CopyButton>
                <span className='text-dim text-xs'>
                  {t('The registration link is shown once')}
                </span>
              </div>
            </div>
          )}
          {replayedNotice && (
            <div
              role='status'
              className='bg-muted/40 text-muted-foreground max-w-2xl rounded-[10px] px-4 py-3 text-sm'
            >
              {replayedNotice}
            </div>
          )}
          {error && <p className='text-destructive text-sm'>{error}</p>}
        </div>
      </SettingsSection>
      {tableSection}
      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
