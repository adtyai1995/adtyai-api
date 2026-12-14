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
import type { Row } from '@tanstack/react-table'
import {
  Pencil,
  Trash2,
  Power,
  PowerOff,
  ArrowUp,
  ArrowDown,
  ShieldAlert,
  Link2,
  KeyRound,
} from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { DataTableRowActionMenu } from '@/components/data-table/core/row-action-menu'
import { Button } from '@/components/ui/button'
import {
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuShortcut,
} from '@/components/ui/dropdown-menu'
import {
  Tooltip,
  TooltipContent,
  TooltipTrigger,
} from '@/components/ui/tooltip'
import type { AdminUserManageAction } from '@/features/auth/secure-verification'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'
import { useAuthStore } from '@/stores/auth-store'

import { manageUser } from '../api'
import {
  USER_STATUS,
  USER_ROLE,
  ERROR_MESSAGES,
  isUserDeleted,
} from '../constants'
import { canManageTargetUser, getUserActionMessage } from '../lib'
import { notifyUserMutation } from '../lib/mutation-feedback'
import type { User } from '../types'
import { useUsers } from './users-context'

const MANAGE_ACTION_TITLES: Record<AdminUserManageAction, string> = {
  disable: 'Verify to disable user',
  enable: 'Verify to enable user',
  promote: 'Verify to promote user',
  demote: 'Verify to demote user',
}

const MANAGE_ACTION_ERRORS: Record<AdminUserManageAction, string> = {
  disable: 'Failed to disable user',
  enable: 'Failed to enable user',
  promote: 'Failed to promote user',
  demote: 'Failed to demote user',
}

function isAnySiteOwner(user: {
  id: number
  adty_site_owner?: boolean
  adty_archived_site_owner?: boolean
  is_site_owner?: boolean
}): boolean {
  return Boolean(
    user.adty_site_owner || user.adty_archived_site_owner || user.is_site_owner
  )
}

interface DataTableRowActionsProps {
  row: Row<User>
}

export function DataTableRowActions({ row }: DataTableRowActionsProps) {
  const { t } = useTranslation()
  const user = row.original
  const operator = useAuthStore((state) => state.auth.user)
  const { setOpen, setCurrentRow, triggerRefresh, requestVerification } =
    useUsers()

  const handleEdit = () => {
    setCurrentRow(user)
    setOpen('update')
  }

  const handleDelete = () => {
    setCurrentRow(user)
    setOpen('delete')
  }

  const handleResetPassword = () => {
    setCurrentRow(user)
    setOpen('reset-password')
  }

  const handleOpenBindings = () => {
    setCurrentRow(user)
    setOpen('bindings')
  }

  const handleOpenResetTwoFA = () => {
    setCurrentRow(user)
    setOpen('reset-2fa')
  }

  const handleManage = async (action: AdminUserManageAction) => {
    try {
      const proof = await requestVerification({
        scope: 'admin.user.manage',
        context: { user_id: user.id, action },
        title: t(MANAGE_ACTION_TITLES[action]),
        description: t(
          'Confirm your identity before changing the account {{username}}.',
          { username: user.username }
        ),
      })
      if (!proof) return
      const result = await manageUser(user.id, action, proof.proof_token)
      if (result.success) {
        notifyUserMutation(result, t(getUserActionMessage(action)), t)
        triggerRefresh()
      } else {
        handleServerError(result, t(MANAGE_ACTION_ERRORS[action]))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t(ERROR_MESSAGES.UNEXPECTED)
      )
    }
  }

  const isDisabled = user.status === USER_STATUS.DISABLED
  const isAdmin = user.role >= USER_ROLE.ADMIN
  const isRoot = user.role === USER_ROLE.ROOT
  // adty: actions follow the operator's admin permissions (task 2.7)
  const canWrite = canAdmin(operator, ADTY_PERMISSIONS.USER_WRITE)
  const canDelete = canAdmin(operator, ADTY_PERMISSIONS.USER_DELETE)
  const operatorIsRoot = operator?.role === USER_ROLE.ROOT
  const canManageTarget = canManageTargetUser(operator, user)
  const canPromoteUser =
    operatorIsRoot &&
    !isAdmin &&
    (user.site_id ?? 0) === 0 &&
    (user.staff_site_id ?? 0) === 0 &&
    !user.is_team_employee &&
    !isAnySiteOwner(user)
  const canToggleStatus = canWrite && canManageTarget
  const canManageBindings = canWrite && canManageTarget
  const canResetPassword = canWrite && canManageTarget
  const canResetTwoFA = canWrite && canManageTarget
  const canDeleteTarget = canDelete && canManageTarget

  if (isUserDeleted(user)) {
    return null
  }

  return (
    <div className='-ml-1.5 flex items-center gap-1'>
      <Tooltip>
        <TooltipTrigger
          render={
            <Button
              variant='ghost'
              size='icon-sm'
              onClick={handleEdit}
              aria-label={t('Edit')}
            />
          }
        >
          <Pencil />
        </TooltipTrigger>
        <TooltipContent>{t('Edit')}</TooltipContent>
      </Tooltip>

      <DataTableRowActionMenu
        ariaLabel={t('Open menu')}
        contentClassName='w-48'
      >
        {canWrite && isDisabled && (
          <DropdownMenuItem
            onClick={() => handleManage('enable')}
            disabled={!canToggleStatus}
          >
            {t('Enable')}
            <DropdownMenuShortcut>
              <Power size={16} />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        )}
        {canWrite && !isDisabled && (
          <DropdownMenuItem
            onClick={() => handleManage('disable')}
            disabled={!canToggleStatus}
          >
            {t('Disable')}
            <DropdownMenuShortcut>
              <PowerOff size={16} />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        )}

        {operatorIsRoot && isAdmin && !isRoot && (
          <DropdownMenuItem onClick={() => handleManage('demote')}>
            {t('Demote')}
            <DropdownMenuShortcut>
              <ArrowDown size={16} />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        )}

        {canPromoteUser && (
          <DropdownMenuItem onClick={() => handleManage('promote')}>
            {t('Promote')}
            <DropdownMenuShortcut>
              <ArrowUp size={16} />
            </DropdownMenuShortcut>
          </DropdownMenuItem>
        )}

        <DropdownMenuItem
          onSelect={(event) => {
            event.preventDefault()
            handleOpenBindings()
          }}
          disabled={!canManageBindings}
        >
          {t('Manage Bindings')}
          <DropdownMenuShortcut>
            <Link2 size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>

        <DropdownMenuSeparator />

        <DropdownMenuItem
          onClick={handleResetPassword}
          disabled={!canResetPassword}
        >
          {t('Reset random password')}
          <DropdownMenuShortcut>
            <KeyRound size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>

        <DropdownMenuItem
          onSelect={(event) => {
            event.preventDefault()
            handleOpenResetTwoFA()
          }}
          disabled={!canResetTwoFA}
        >
          {t('Reset 2FA')}
          <DropdownMenuShortcut>
            <ShieldAlert size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>

        <DropdownMenuSeparator />

        <DropdownMenuItem
          onClick={handleDelete}
          className='text-destructive focus:text-destructive'
          disabled={!canDeleteTarget}
        >
          {t('Delete')}
          <DropdownMenuShortcut>
            <Trash2 size={16} />
          </DropdownMenuShortcut>
        </DropdownMenuItem>
      </DataTableRowActionMenu>
    </div>
  )
}
