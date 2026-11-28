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
import { useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { PasswordInput } from '@/components/password-input'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api } from '@/lib/api'
import { formatUserIdentity } from '@/lib/format-user-identity'
import {
  createServerError,
  requireServerSuccess,
} from '@/lib/server-error-message'

import {
  MEMBER_STATUS_LABELS,
  type TeamActionRunner,
  type TeamMember,
  type TeamMine,
} from './team-types'

type TeamMembersSectionProps = {
  team: TeamMine
  isActive: boolean
  pending: boolean
  error: string
  onClearError: () => void
  onRun: TeamActionRunner
}

/** Team members list, independent employee creation, and member management dialogs. */
export function TeamMembersSection(props: TeamMembersSectionProps) {
  const { t } = useTranslation()
  const [employeeUsername, setEmployeeUsername] = useState('')
  const [employeePassword, setEmployeePassword] = useState('')
  const [deleteEmployee, setDeleteEmployee] = useState<TeamMember | null>(null)
  const [resetMember, setResetMember] = useState<TeamMember | null>(null)
  const [resetPassword, setResetPassword] = useState('')

  const members = props.team.members ?? []

  if (!props.isActive) {
    return (
      <div className='flex flex-col gap-2'>
        <h3 className='text-sm font-medium'>{t('Members')}</h3>
        {members.map((member) => (
          <div
            key={member.user_id}
            className='flex flex-wrap items-center justify-between gap-3 text-sm'
          >
            <span className='min-w-0 truncate'>
              {formatUserIdentity(member.user_id, member.username)} ·{' '}
              {member.role === 'leader' ? t('Leader') : t('Member')} ·{' '}
              {t(MEMBER_STATUS_LABELS[member.status] ?? member.status)}
            </span>
          </div>
        ))}
      </div>
    )
  }

  return (
    <>
      <div className='flex flex-col gap-2'>
        <h3 className='text-sm font-medium'>{t('Members')}</h3>
        <form
          className='grid gap-3 sm:grid-cols-2'
          onSubmit={(event) => {
            event.preventDefault()
            if (
              props.pending ||
              !employeeUsername.trim() ||
              !employeePassword
            ) {
              return
            }
            void props.onRun(async () => {
              const response = await api.post(
                `/api/adty/teams/${props.team.team_id}/employees`,
                {
                  username: employeeUsername.trim(),
                  password: employeePassword,
                }
              )
              if (!response.data?.success) {
                throw createServerError(response.data, t('Failed to save'))
              }
              setEmployeeUsername('')
              setEmployeePassword('')
            })
          }}
        >
          <div className='flex flex-col gap-1'>
            <Label htmlFor='team-employee-username'>
              {t('Employee username')}
            </Label>
            <Input
              id='team-employee-username'
              autoComplete='off'
              maxLength={20}
              value={employeeUsername}
              onChange={(event) => setEmployeeUsername(event.target.value)}
            />
          </div>
          <div className='flex flex-col gap-1'>
            <Label htmlFor='team-employee-password'>
              {t('Employee password')}
            </Label>
            <PasswordInput
              id='team-employee-password'
              autoComplete='new-password'
              value={employeePassword}
              onChange={(event) => setEmployeePassword(event.target.value)}
            />
          </div>
          <Button
            type='submit'
            variant='outline'
            disabled={
              props.pending || !employeeUsername.trim() || !employeePassword
            }
          >
            {t('Create employee')}
          </Button>
        </form>
        {members.map((member) => (
          <div
            key={member.user_id}
            className='flex flex-wrap items-center justify-between gap-3 text-sm'
          >
            <span className='min-w-0 truncate'>
              {formatUserIdentity(member.user_id, member.username)} ·{' '}
              {member.role === 'leader' ? t('Leader') : t('Member')} ·{' '}
              {t(MEMBER_STATUS_LABELS[member.status] ?? member.status)}
            </span>
            <div className='flex flex-wrap gap-1.5'>
              {member.role !== 'leader' && member.status === 'active' && (
                <Button
                  type='button'
                  variant='outline'
                  size='sm'
                  disabled={props.pending}
                  onClick={() =>
                    void props.onRun(async () => {
                      const response = await api.post(
                        `/api/adty/teams/${props.team.team_id}/members/${member.user_id}/disable`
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
                  {t('Disable member')}
                </Button>
              )}
              {member.role !== 'leader' &&
                member.independent_employee &&
                member.status === 'disabled' && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={props.pending}
                    onClick={() =>
                      void props.onRun(async () => {
                        const response = await api.post(
                          `/api/adty/teams/${props.team.team_id}/members/${member.user_id}/enable`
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
                    {t('Enable employee')}
                  </Button>
                )}
              {member.role !== 'leader' &&
                member.independent_employee &&
                (member.status === 'active' ||
                  member.status === 'disabled') && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={props.pending}
                    onClick={() => {
                      props.onClearError()
                      setResetPassword('')
                      setResetMember(member)
                    }}
                  >
                    {t('Reset password')}
                  </Button>
                )}
              {member.role !== 'leader' &&
                member.independent_employee &&
                member.status !== 'deleted' && (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    disabled={props.pending}
                    onClick={() => {
                      props.onClearError()
                      setDeleteEmployee(member)
                    }}
                  >
                    {t('Delete employee')}
                  </Button>
                )}
            </div>
          </div>
        ))}
      </div>
      <Dialog
        open={resetMember !== null}
        onOpenChange={(open) => {
          if (!open && !props.pending) {
            setResetMember(null)
            setResetPassword('')
            props.onClearError()
          }
        }}
        title={t('Reset employee password')}
        description={t(
          'Set a new password for {{name}}. Their existing sign-in sessions will be revoked immediately.',
          {
            name: resetMember
              ? formatUserIdentity(resetMember.user_id, resetMember.username)
              : '',
          }
        )}
        footer={
          <>
            <Button
              type='button'
              variant='outline'
              disabled={props.pending}
              onClick={() => {
                setResetMember(null)
                setResetPassword('')
              }}
            >
              {t('Cancel')}
            </Button>
            <Button
              type='button'
              variant='brand'
              disabled={props.pending || !resetPassword}
              onClick={() => {
                if (!resetMember) return
                const userId = resetMember.user_id
                void props.onRun(async () => {
                  const response = await api.post(
                    `/api/adty/teams/${props.team.team_id}/members/${userId}/password`,
                    { password: resetPassword }
                  )
                  requireServerSuccess(response.data)
                  setResetMember(null)
                  setResetPassword('')
                  toast.success(t('Password updated'))
                })
              }}
            >
              {t('Save')}
            </Button>
          </>
        }
      >
        <div className='flex flex-col gap-2'>
          <div className='flex flex-col gap-1'>
            <Label htmlFor='team-employee-reset-password'>
              {t('New password')}
            </Label>
            <PasswordInput
              id='team-employee-reset-password'
              autoComplete='new-password'
              value={resetPassword}
              onChange={(event) => setResetPassword(event.target.value)}
            />
          </div>
          {props.error && (
            <p role='alert' className='text-destructive text-sm'>
              {props.error}
            </p>
          )}
        </div>
      </Dialog>
      <ConfirmDialog
        open={deleteEmployee !== null}
        onOpenChange={(open) => {
          if (!open && !props.pending) {
            setDeleteEmployee(null)
            props.onClearError()
          }
        }}
        title={t('Delete employee')}
        desc={
          deleteEmployee
            ? formatUserIdentity(
                deleteEmployee.user_id,
                deleteEmployee.username
              )
            : ''
        }
        confirmText={t('Confirm delete')}
        destructive
        isLoading={props.pending}
        handleConfirm={() => {
          if (!deleteEmployee) return
          const userId = deleteEmployee.user_id
          void props.onRun(async () => {
            const response = await api.post(
              `/api/adty/teams/${props.team.team_id}/members/${userId}/delete`
            )
            if (!response.data?.success) {
              throw createServerError(response.data, t('Failed to save'))
            }
            setDeleteEmployee(null)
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
