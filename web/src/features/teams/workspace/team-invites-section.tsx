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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { CopyButton } from '@/components/copy-button'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { teamRegistrationUrl } from '@/features/teams/registration/api'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import { formatTimestamp } from '@/lib/format'
import {
  createServerError,
  getServerErrorMessage,
  getServerMessage,
} from '@/lib/server-error-message'

import {
  INVITE_STATUS_LABELS,
  type TeamActionRunner,
  type TeamInvite,
  type TeamMine,
} from './team-types'

type TeamInvitesSectionProps = {
  team: TeamMine
  pending: boolean
  onPendingChange: (pending: boolean) => void
  onErrorChange: (message: string) => void
  onRun: TeamActionRunner
}

const MAX_EMPLOYEE_INVITE_TTL_HOURS = 7 * 24

/** Issues employee registration invite links and lists / revokes team invites. */
export function TeamInvitesSection(props: TeamInvitesSectionProps) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const [issued, setIssued] = useState('')
  const [ttlHours, setTtlHours] = useState('24')
  const [ttlError, setTtlError] = useState(false)

  const employeeLink = issued
    ? `${teamRegistrationUrl(issued)}?kind=employee`
    : ''

  const invites = useAuthQuery({
    queryKey: ['adty-team', 'invites', props.team.team_id],
    enabled: Boolean(props.team.team_id),
    queryFn: async () => {
      const response = await api.get(
        `/api/adty/teams/${props.team.team_id}/invites`
      )
      const body = response.data as {
        success?: boolean
        data?: { items?: TeamInvite[] }
      }
      if (!body.success) throw createServerError(body, t('Failed to load data'))
      return body.data?.items ?? []
    },
  })

  const issueInvite = async () => {
    const hours = Number(ttlHours)
    const ttlSeconds = Math.round(hours * 3600)
    props.onErrorChange('')
    if (
      !Number.isFinite(hours) ||
      hours > MAX_EMPLOYEE_INVITE_TTL_HOURS ||
      ttlSeconds <= 0
    ) {
      setTtlError(true)
      return
    }
    props.onPendingChange(true)
    try {
      const response = await api.post(
        `/api/adty/teams/${props.team.team_id}/invites`,
        {
          ttl_seconds: ttlSeconds,
        }
      )
      const body = response.data as {
        success?: boolean
        message?: string
        data?: { code?: string }
      }
      if (!body.success || !body.data?.code) {
        props.onErrorChange(getServerMessage(body) || t('Failed to save'))
        return
      }
      setIssued(body.data.code)
      void queryClient.invalidateQueries({ queryKey: ['adty-team', 'invites'] })
    } catch (cause) {
      props.onErrorChange(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      props.onPendingChange(false)
    }
  }

  return (
    <>
      <div className='flex flex-col gap-1'>
        <Label htmlFor='team-invite-ttl'>{t('Validity (hours)')}</Label>
        <Input
          id='team-invite-ttl'
          value={ttlHours}
          inputMode='decimal'
          autoComplete='off'
          aria-invalid={ttlError}
          aria-describedby={ttlError ? 'team-invite-ttl-error' : undefined}
          onChange={(event) => {
            setTtlHours(event.target.value)
            setTtlError(false)
          }}
        />
        {ttlError && (
          <p
            id='team-invite-ttl-error'
            className='text-destructive text-xs'
            role='alert'
          >
            {t(
              'Invite validity must be greater than 0 and no more than {{hours}} hours',
              { hours: MAX_EMPLOYEE_INVITE_TTL_HOURS }
            )}
          </p>
        )}
      </div>
      <Button
        type='button'
        variant='outline'
        disabled={props.pending}
        onClick={() => void issueInvite()}
      >
        {t('Create invite')}
      </Button>
      {issued && (
        <div className='flex flex-col gap-1'>
          <Label htmlFor='employee-registration-link'>
            {t('Employee registration link')}
          </Label>
          <div className='flex min-w-0 items-center gap-2'>
            <Input
              id='employee-registration-link'
              readOnly
              value={employeeLink}
            />
            <CopyButton
              value={employeeLink}
              tooltip={t('Copy employee registration link')}
            />
          </div>
        </div>
      )}
      <p className='text-muted-foreground text-sm'>
        {t('The invite code is shown once')}
      </p>
      <div className='flex flex-col gap-2'>
        <h3 className='text-sm font-medium'>{t('Invites')}</h3>
        {invites.isPending && <LoadingState className='min-h-24' />}
        {invites.isError && (
          <ErrorState
            className='min-h-32'
            onRetry={() => void invites.refetch()}
          />
        )}
        {invites.isSuccess && invites.data.length === 0 && (
          <p className='text-muted-foreground text-sm'>{t('No invites yet')}</p>
        )}
        {invites.isSuccess &&
          invites.data.map((row) => (
            <div
              key={row.id}
              className='flex items-center justify-between gap-3 text-sm'
            >
              <span className='min-w-0 truncate'>
                #{row.id} · {t(INVITE_STATUS_LABELS[row.status] ?? row.status)}{' '}
                · {t('Validity')}:{' '}
                {row.expires_at ? formatTimestamp(row.expires_at) : '—'}
              </span>
              {row.status === 'outstanding' && (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={props.pending}
                  onClick={() =>
                    void props.onRun(async () => {
                      const response = await api.post(
                        `/api/adty/teams/${props.team.team_id}/invites/${row.id}/revoke`
                      )
                      if (!response.data?.success) {
                        throw createServerError(
                          response.data,
                          t('Failed to save')
                        )
                      }
                    })
                  }
                >
                  {t('Revoke invite')}
                </Button>
              )}
            </div>
          ))}
      </div>
    </>
  )
}
