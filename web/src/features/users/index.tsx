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

import { ConfirmDialog } from '@/components/confirm-dialog'
import { SectionPageLayout } from '@/components/layout'
import { handleServerError } from '@/lib/handle-server-error'
import { AuthOperationError } from '@/lib/secure-verification'

import { resetUserTwoFA } from './api'
import { UserBindingDialog } from './components/dialogs/user-binding-dialog'
import { useUsers } from './components/users-context'
import { UsersDeleteDialog } from './components/users-delete-dialog'
import { UsersMutateDrawer } from './components/users-mutate-drawer'
import { UsersPrimaryButtons } from './components/users-primary-buttons'
import { UsersProvider } from './components/users-provider'
import { UsersResetPasswordDialog } from './components/users-reset-password-dialog'
import { UsersTable } from './components/users-table'
import { ERROR_MESSAGES } from './constants'
import { notifyUserMutation } from './lib/mutation-feedback'

function UsersContent() {
  const { t } = useTranslation()
  const {
    open,
    setOpen,
    currentRow,
    triggerRefresh,
    requestVerification,
    verificationActive,
  } = useUsers()

  const [isResettingTwoFA, setIsResettingTwoFA] = useState(false)

  const handleResetTwoFA = async () => {
    if (!currentRow || isResettingTwoFA) return
    setIsResettingTwoFA(true)
    try {
      const proof = await requestVerification({
        scope: 'admin.user.2fa.disable',
        context: { user_id: currentRow.id },
        title: t('Verify to reset 2FA'),
        description: t(
          'Confirm your identity before changing the account {{username}}.',
          { username: currentRow.username }
        ),
      })
      if (!proof) return
      const result = await resetUserTwoFA(currentRow.id, proof.proof_token)
      if (result.success) {
        notifyUserMutation(result, t('Two-factor authentication reset'), t)
        triggerRefresh()
      } else {
        handleServerError(result, t('Failed to reset 2FA'))
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t(ERROR_MESSAGES.UNEXPECTED)
      )
    } finally {
      setIsResettingTwoFA(false)
      setOpen(null)
    }
  }

  return (
    <>
      <SectionPageLayout fixedContent>
        <SectionPageLayout.Title>{t('Users')}</SectionPageLayout.Title>
        <SectionPageLayout.Description>
          {t('Administer user accounts and roles.')}
        </SectionPageLayout.Description>
        <SectionPageLayout.Actions>
          <UsersPrimaryButtons />
        </SectionPageLayout.Actions>
        <SectionPageLayout.Content>
          <UsersTable />
        </SectionPageLayout.Content>
      </SectionPageLayout>

      <UsersMutateDrawer
        open={open === 'create' || open === 'update'}
        onOpenChange={(isOpen) => !isOpen && setOpen(null)}
        currentRow={open === 'update' ? currentRow || undefined : undefined}
      />
      <UsersDeleteDialog />
      <UsersResetPasswordDialog />
      <ConfirmDialog
        open={
          open === 'reset-2fa' && Boolean(currentRow) && !verificationActive
        }
        onOpenChange={(isOpen) => {
          if (!isOpen && (isResettingTwoFA || verificationActive)) return
          if (!isOpen) setOpen(null)
        }}
        title={t('Reset Two-Factor Authentication')}
        desc={t(
          'Reset 2FA for {{username}}? The user must set up 2FA again to continue using it.',
          { username: currentRow?.username ?? '' }
        )}
        confirmText={t('Reset 2FA')}
        isLoading={isResettingTwoFA || verificationActive}
        handleConfirm={handleResetTwoFA}
      />
      {currentRow && (
        <UserBindingDialog
          open={open === 'bindings'}
          onOpenChange={(isOpen) => !isOpen && setOpen(null)}
          userId={currentRow.id}
          onUnbindSuccess={triggerRefresh}
        />
      )}
    </>
  )
}

export function Users() {
  return (
    <UsersProvider>
      <UsersContent />
    </UsersProvider>
  )
}
