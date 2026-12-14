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
import { useNavigate } from '@tanstack/react-router'
import { useState } from 'react'
import { useTranslation } from 'react-i18next'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { useResetAuthQueries } from '@/hooks/use-auth-query'
import { api, getSelf } from '@/lib/api'
import { formatQuota } from '@/lib/format'
import { createServerError } from '@/lib/server-error-message'
import { parsePositiveIntId } from '@/lib/url-validation'
import { useAuthStore, type AuthUser } from '@/stores/auth-store'

import {
  TEAM_KEY_STATUS_LABELS,
  type TeamActionRunner,
  type TeamMine,
} from './team-types'

// Never show an old payer or price while the new quote is loading.
const TEAM_KEY_QUERIES = ['keys', 'api-key', 'pricing', 'user-groups']

type TeamBindAndLifecycleActionsProps = {
  team: TeamMine
  pending: boolean
  error: string
  onClearError: () => void
  onRun: TeamActionRunner
}

/** Key binding controls plus Close team (leader) or Leave team (member) lifecycle action. */
export function TeamBindAndLifecycleActions(
  props: TeamBindAndLifecycleActionsProps
) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const resetKeyPrices = useResetAuthQueries(TEAM_KEY_QUERIES)
  const navigate = useNavigate()
  const [tokenId, setTokenId] = useState('')
  const [confirmClose, setConfirmClose] = useState(false)
  const [confirmLeave, setConfirmLeave] = useState(false)
  const currentUserId = useAuthStore((state) => state.auth.user?.id)

  const team = props.team
  const isLeader = team.role === 'leader'
  const tokenInputId = isLeader ? 'leader-token' : 'team-token'

  const selfMember =
    team.members?.find((member) => member.user_id === currentUserId) ??
    (!isLeader && team.members?.length === 1 ? team.members[0] : undefined)
  const independentEmployeeFlag =
    team.independent_employee ?? selfMember?.independent_employee

  let leaveConfirmDescription = t(
    'Leaving the team revokes your bound team keys immediately. If this is an independent team employee account, it will be permanently disabled and cannot be recovered.'
  )
  if (independentEmployeeFlag === true) {
    leaveConfirmDescription = t(
      'After leaving the team, this independent employee account will be permanently disabled and cannot be recovered, and all bound team keys will be revoked immediately.'
    )
  } else if (independentEmployeeFlag === false) {
    leaveConfirmDescription = t(
      'After leaving the team, you will lose access to the team shared quota and your bound team keys will be revoked.'
    )
  }

  const parsedTokenId = parsePositiveIntId(tokenId)
  const tokenIdInvalid = tokenId.trim() !== '' && parsedTokenId === null

  const bindKey = () => {
    if (parsedTokenId === null) return
    void props.onRun(async () => {
      const response = await api.post(`/api/adty/teams/${team.team_id}/keys`, {
        token_id: parsedTokenId,
      })
      if (!response.data?.success) {
        throw createServerError(response.data, t('Failed to save'))
      }
      resetKeyPrices()
      setTokenId('')
    })
  }

  const bindControls = (
    <>
      <div className='flex flex-col gap-1'>
        <Label htmlFor={tokenInputId}>{t('Token id')}</Label>
        <Input
          id={tokenInputId}
          value={tokenId}
          inputMode='numeric'
          aria-invalid={tokenIdInvalid}
          onChange={(event) => setTokenId(event.target.value)}
        />
      </div>
      <Button
        type='button'
        variant='outline'
        disabled={props.pending || parsedTokenId === null}
        onClick={bindKey}
      >
        {t('Bind key')}
      </Button>
    </>
  )

  if (isLeader) {
    const closeConfirmDescription = t(
      'Closing this team is permanent and cannot be undone. Remaining shared balance ({{balance}}) will be locked in the closed team account, all bound team API keys will be revoked immediately, and all independent team employee accounts will be permanently disabled.',
      { balance: formatQuota(team.shared_quota) }
    )
    return (
      <>
        {bindControls}
        <Button
          type='button'
          variant='outline'
          disabled={props.pending}
          onClick={() => {
            props.onClearError()
            setConfirmClose(true)
          }}
        >
          {t('Close team')}
        </Button>
        <ConfirmDialog
          open={confirmClose}
          onOpenChange={(open) => {
            if (!open && !props.pending) {
              setConfirmClose(false)
              props.onClearError()
            }
          }}
          title={t('Close team')}
          desc={closeConfirmDescription}
          confirmText={t('Confirm close')}
          destructive
          isLoading={props.pending}
          handleConfirm={() => {
            void props.onRun(async () => {
              const response = await api.post(
                `/api/adty/teams/${team.team_id}/close`
              )
              if (!response.data?.success) {
                throw createServerError(response.data, t('Failed to save'))
              }
              resetKeyPrices()
              setConfirmClose(false)
            })
          }}
        >
          {props.error && (
            <p role='alert' className='text-destructive text-sm'>
              {props.error}
            </p>
          )}
        </ConfirmDialog>
      </>
    )
  }

  return (
    <>
      <div className='flex flex-col gap-2'>
        {bindControls}
        <Button
          type='button'
          variant='outline'
          disabled={props.pending}
          onClick={() => {
            props.onClearError()
            setConfirmLeave(true)
          }}
        >
          {t('Leave team')}
        </Button>
      </div>
      <ConfirmDialog
        open={confirmLeave}
        onOpenChange={(open) => {
          if (!open && !props.pending) {
            setConfirmLeave(false)
            props.onClearError()
          }
        }}
        title={t('Leave team')}
        desc={leaveConfirmDescription}
        confirmText={t('Confirm leave')}
        destructive
        isLoading={props.pending}
        handleConfirm={() => {
          void props.onRun(async () => {
            const response = await api.post(
              `/api/adty/teams/${team.team_id}/leave`
            )
            if (!response.data?.success) {
              throw createServerError(response.data, t('Failed to save'))
            }
            resetKeyPrices()
            setConfirmLeave(false)
            try {
              const selfRes = await getSelf()
              if (selfRes?.success && selfRes.data) {
                useAuthStore.getState().auth.setUser(selfRes.data as AuthUser)
              }
            } catch {
              // Independent employee sessions may already be revoked on leave.
            }
            void queryClient.invalidateQueries({ queryKey: ['user', 'self'] })
            void navigate({
              to: '/dashboard/$section',
              params: { section: 'overview' },
              replace: true,
            })
          })
        }}
      >
        {props.error && (
          <p role='alert' className='text-destructive text-sm'>
            {props.error}
          </p>
        )}
      </ConfirmDialog>
    </>
  )
}

type TeamKeysSectionProps = {
  team: TeamMine
  isActive: boolean
  pending: boolean
  onRun: TeamActionRunner
}

/** Displays keys bound to the team with revoke action while active. */
export function TeamKeysSection(props: TeamKeysSectionProps) {
  const { t } = useTranslation()
  const resetKeyPrices = useResetAuthQueries(TEAM_KEY_QUERIES)
  const keys = props.team.keys ?? []

  return (
    <div className='flex flex-col gap-2'>
      <h3 className='text-sm font-medium'>{t('Team keys')}</h3>
      {keys.length === 0 && (
        <p className='text-muted-foreground text-sm'>{t('No team keys')}</p>
      )}
      {keys.map((key) => (
        <div
          key={key.token_id}
          className='flex items-center justify-between gap-3 text-sm'
        >
          <span className='min-w-0 truncate tabular-nums'>
            {key.name || key.token_id} ·{' '}
            {t(TEAM_KEY_STATUS_LABELS[key.status] ?? key.status)}
          </span>
          {props.isActive &&
            (key.binding_status ?? key.status) === 'active' &&
            key.status !== 'deleted' && (
              <Button
                type='button'
                variant='outline'
                size='sm'
                disabled={props.pending}
                onClick={() =>
                  void props.onRun(async () => {
                    const response = await api.post(
                      `/api/adty/teams/${props.team.team_id}/keys/${key.token_id}/revoke`
                    )
                    if (!response.data?.success) {
                      throw createServerError(
                        response.data,
                        t('Failed to save')
                      )
                    }
                    resetKeyPrices()
                  })
                }
              >
                {t('Revoke key')}
              </Button>
            )}
        </div>
      ))}
    </div>
  )
}
