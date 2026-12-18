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
import { useEffect, useRef, useState } from 'react'
import { useForm } from 'react-hook-form'
import { useTranslation } from 'react-i18next'

import {
  sideDrawerContentClassName,
  sideDrawerFooterClassName,
  sideDrawerFormClassName,
  sideDrawerHeaderClassName,
} from '@/components/drawer-layout'
import { Button } from '@/components/ui/button'
import { Form } from '@/components/ui/form'
import {
  Sheet,
  SheetClose,
  SheetContent,
  SheetDescription,
  SheetFooter,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import { UserLedgerDialog } from '@/features/users/components/user-ledger-dialog'
import { useAuthQuery } from '@/hooks/use-auth-query'
import {
  EMPTY_PERMISSION_CATALOG,
  normalizeAdminPermissions,
  type AdminPermissionMatrix,
} from '@/lib/admin-permissions'
import { ADTY_PERMISSIONS, canAdmin } from '@/lib/adty-permissions'
import { handleServerError } from '@/lib/handle-server-error'
import { accountPasswordSchema } from '@/lib/password-policy'
import { ROLE } from '@/lib/roles'
import { AuthOperationError } from '@/lib/secure-verification'
import { requireServerSuccess } from '@/lib/server-error-message'
import { useAuthStore } from '@/stores/auth-store'

import { createUser, getPermissionCatalog, getUser, updateUser } from '../api'
import { ERROR_MESSAGES, SUCCESS_MESSAGES } from '../constants'
import {
  canResetTargetPassword,
  isAnySiteOwner,
  transformFormDataToPayload,
  transformUserToFormDefaults,
  USER_FORM_DEFAULT_VALUES,
  userFormSchema,
  type UserFormValues,
} from '../lib'
import { notifyUserMutation } from '../lib/mutation-feedback'
import type { User } from '../types'
import { UserBasicSection } from './mutate-drawer/user-basic-section'
import { UserBindingsSection } from './mutate-drawer/user-bindings-section'
import { UserPermissionsSection } from './mutate-drawer/user-permissions-section'
import { UserQuotaSection } from './mutate-drawer/user-quota-section'
import { UserQuotaDialog } from './user-quota-dialog'
import { useUsers } from './users-context'
import { UsersResetPasswordDialog } from './users-reset-password-dialog'

type UsersMutateDrawerProps = {
  open: boolean
  onOpenChange: (open: boolean) => void
  currentRow?: User
}

export function UsersMutateDrawer({
  open,
  onOpenChange,
  currentRow,
}: UsersMutateDrawerProps) {
  const { t } = useTranslation()

  const isUpdate = !!currentRow
  const targetUserId = currentRow?.id
  const { triggerRefresh, requestVerification, verificationActive } = useUsers()
  const currentUser = useAuthStore((s) => s.auth.user)
  const canEditAdminPermissions = currentUser?.role === ROLE.SUPER_ADMIN
  const canSubmit = canAdmin(
    currentUser,
    isUpdate ? ADTY_PERMISSIONS.USER_WRITE : ADTY_PERMISSIONS.USER_CREATE
  )
  // GAP-P1-09: Only Root (SUPER_ADMIN) can directly adjust user balances.
  const canAdjustQuota = currentUser?.role === ROLE.SUPER_ADMIN
  const [isSubmitting, setIsSubmitting] = useState(false)
  const [quotaDialogOpen, setQuotaDialogOpen] = useState(false)
  // Adjustments use exact quota units, separate from the form display.
  const [currentQuotaRaw, setCurrentQuotaRaw] = useState(0)
  const [currentLiveQuota, setCurrentLiveQuota] = useState(0)
  const [ledgerOpen, setLedgerOpen] = useState(false)
  const [resetPasswordOpen, setResetPasswordOpen] = useState(false)
  const [loadedUser, setLoadedUser] = useState<User>()
  const loadedTargetId = loadedUser?.id
  const isTargetLoaded =
    !isUpdate || (targetUserId !== undefined && loadedTargetId === targetUserId)
  const siteUser = isTargetLoaded ? loadedUser : undefined
  // Matrix as loaded from the server; an unchanged matrix is not resubmitted so
  // routine edits of an administrator do not require step-up verification.
  const loadedPermissions = useRef<AdminPermissionMatrix | undefined>(undefined)

  // Permission catalog is owned by the backend; fetched once and reused.
  const { data: permissionCatalog = EMPTY_PERMISSION_CATALOG } = useAuthQuery({
    queryKey: ['admin-permission-catalog', currentUser?.id],
    queryFn: getPermissionCatalog,
    enabled: open && canEditAdminPermissions && Boolean(currentUser?.id),
    staleTime: 5 * 60 * 1000,
  })

  const form = useForm<UserFormValues>({
    resolver: zodResolver(userFormSchema),
    defaultValues: USER_FORM_DEFAULT_VALUES,
  })

  // Load existing data when updating
  useEffect(() => {
    let cancelled = false
    setLoadedUser(undefined)
    loadedPermissions.current = undefined
    setCurrentQuotaRaw(0)
    setCurrentLiveQuota(0)
    setQuotaDialogOpen(false)
    setLedgerOpen(false)
    setResetPasswordOpen(false)
    form.reset(USER_FORM_DEFAULT_VALUES)

    if (open && isUpdate && targetUserId !== undefined) {
      getUser(targetUserId)
        .then((result) => {
          if (cancelled) return
          if (result.success && result.data) {
            setLoadedUser(result.data)
            loadedPermissions.current = result.data.admin_permissions
            setCurrentQuotaRaw(result.data.quota)
            setCurrentLiveQuota(result.data.live_quota ?? result.data.quota)
            form.reset(transformUserToFormDefaults(result.data))
          } else {
            handleServerError(result, t('Failed to load'))
          }
        })
        .catch((error) => {
          if (!cancelled) handleServerError(error, t('Failed to load'))
        })
    }
    return () => {
      cancelled = true
    }
  }, [open, isUpdate, targetUserId, form, t])

  const selectedRole = form.watch('role')
  const targetIsAdmin =
    (selectedRole ?? (isTargetLoaded ? loadedUser?.role : 0) ?? 0) >= ROLE.ADMIN
  const targetForReset = loadedUser ?? currentRow
  const passwordLockedForSiteOwner =
    isUpdate &&
    Boolean(targetForReset) &&
    currentUser?.role !== ROLE.SUPER_ADMIN &&
    isAnySiteOwner(targetForReset)
  const canResetRandomPassword =
    isUpdate &&
    Boolean(targetForReset) &&
    canSubmit &&
    isTargetLoaded &&
    Boolean(
      targetForReset && canResetTargetPassword(currentUser, targetForReset)
    )

  const onSubmit = async (data: UserFormValues) => {
    if (isUpdate && !isTargetLoaded) return
    const action = isUpdate
      ? ADTY_PERMISSIONS.USER_WRITE
      : ADTY_PERMISSIONS.USER_CREATE
    const latestOperator = useAuthStore.getState().auth.user
    if (!canAdmin(latestOperator, action)) return
    if (
      isUpdate &&
      data.password &&
      latestOperator?.role !== ROLE.SUPER_ADMIN &&
      isAnySiteOwner(targetForReset)
    ) {
      form.setError('password', {
        type: 'manual',
        message: t("Only Root can change a site owner's password."),
      })
      return
    }
    if (!isUpdate || data.password) {
      const password = data.password ?? ''
      if (isUpdate && (targetForReset?.staff_site_id ?? 0) > 0) {
        const len = [...password].length
        if (len < 15 || len > 128) {
          form.setError('password', {
            type: 'manual',
            message: t(
              'Staff passwords must contain between 15 and 128 characters.'
            ),
          })
          return
        }
      } else if (!accountPasswordSchema.safeParse(password).success) {
        form.setError('password', {
          type: 'manual',
          message: t('Password must contain between 8 and 128 characters.'),
        })
        return
      }
    }

    setIsSubmitting(true)
    try {
      const payload = transformFormDataToPayload(
        data,
        currentRow?.id,
        permissionCatalog
      )
      if (
        isUpdate &&
        payload.admin_permissions &&
        JSON.stringify(payload.admin_permissions) ===
          JSON.stringify(
            normalizeAdminPermissions(
              loadedPermissions.current,
              permissionCatalog
            )
          )
      ) {
        delete payload.admin_permissions
      }
      // All admin user mutations require interactive step-up verification
      // bound to the target user ID or created account role.
      let proofToken: string | undefined
      if (isUpdate && currentRow) {
        const proof = await requestVerification({
          scope: 'admin.user.update',
          context: { user_id: currentRow.id },
          title: t('Verify to update user credentials'),
          description: t(
            'Confirm your identity before changing the account {{username}}.',
            { username: currentRow.username }
          ),
        })
        if (!proof) return
        proofToken = proof.proof_token
      } else {
        const targetRole = payload.role ?? ROLE.USER
        const proof = await requestVerification({
          scope: 'admin.user.create',
          context: { role: targetRole },
          title: t('Verify to create user'),
          description: t(
            'Confirm your identity before creating a new user account.'
          ),
        })
        if (!proof) return
        proofToken = proof.proof_token
      }
      if (!canAdmin(useAuthStore.getState().auth.user, action)) return
      const result = isUpdate
        ? await updateUser(
            payload as typeof payload & { id: number },
            proofToken
          )
        : await createUser(payload, proofToken)

      if (result.success) {
        notifyUserMutation(
          result,
          isUpdate
            ? t(SUCCESS_MESSAGES.USER_UPDATED)
            : t(SUCCESS_MESSAGES.USER_CREATED),
          t
        )
        onOpenChange(false)
        triggerRefresh()
      } else {
        handleServerError(
          result,
          t(
            isUpdate
              ? ERROR_MESSAGES.UPDATE_FAILED
              : ERROR_MESSAGES.CREATE_FAILED
          )
        )
      }
    } catch (error) {
      handleServerError(
        AuthOperationError.from(error),
        t(ERROR_MESSAGES.UNEXPECTED)
      )
    } finally {
      setIsSubmitting(false)
    }
  }

  const refreshUserData = async () => {
    if (!currentRow) return
    try {
      const result = requireServerSuccess(await getUser(currentRow.id))
      if (result.success && result.data) {
        setLoadedUser(result.data)
        loadedPermissions.current = result.data.admin_permissions
        setCurrentQuotaRaw(result.data.quota)
        setCurrentLiveQuota(result.data.live_quota ?? result.data.quota)
        form.reset(transformUserToFormDefaults(result.data))
      }
      triggerRefresh()
    } catch (error) {
      handleServerError(error, t('Failed to load'))
    }
  }

  return (
    <>
      <Sheet
        open={open && !verificationActive}
        onOpenChange={(v) => {
          if (isSubmitting || verificationActive) return
          onOpenChange(v)
          if (!v) {
            form.reset()
          }
        }}
      >
        <SheetContent
          className={sideDrawerContentClassName('sm:max-w-[600px]')}
        >
          <SheetHeader className={sideDrawerHeaderClassName()}>
            <SheetTitle>
              {isUpdate ? t('Update') : t('Create')} {t('User')}
            </SheetTitle>
            <SheetDescription>
              {isUpdate
                ? t('Update the user by providing necessary info.')
                : t('Add a new user by providing necessary info.')}
            </SheetDescription>
          </SheetHeader>
          <Form {...form}>
            <form
              id='user-form'
              onSubmit={form.handleSubmit(onSubmit)}
              className={sideDrawerFormClassName()}
            >
              <UserBasicSection
                form={form}
                isUpdate={isUpdate}
                siteUser={siteUser}
                canEditAdminPermissions={canEditAdminPermissions}
                canResetRandomPassword={canResetRandomPassword}
                passwordLockedForSiteOwner={passwordLockedForSiteOwner}
                isSubmitting={isSubmitting}
                onOpenResetPassword={() => setResetPasswordOpen(true)}
              />

              {isUpdate && (
                <UserQuotaSection
                  form={form}
                  userId={currentRow?.id}
                  isTargetLoaded={isTargetLoaded}
                  canAdjustQuota={canAdjustQuota}
                  onOpenQuotaDialog={() => setQuotaDialogOpen(true)}
                  onOpenLedgerDialog={() => setLedgerOpen(true)}
                />
              )}

              {canEditAdminPermissions &&
                targetIsAdmin &&
                permissionCatalog.resources.length > 0 && (
                  <UserPermissionsSection
                    form={form}
                    permissionCatalog={permissionCatalog}
                    currentUser={currentUser}
                  />
                )}

              {isUpdate && (
                <UserBindingsSection
                  loadedUser={loadedUser}
                  isTargetLoaded={isTargetLoaded}
                />
              )}
            </form>
          </Form>
          <SheetFooter className={sideDrawerFooterClassName()}>
            <SheetClose
              disabled={isSubmitting || verificationActive}
              render={
                <Button
                  type='button'
                  variant='outline'
                  disabled={isSubmitting || verificationActive}
                />
              }
            >
              {t('Close')}
            </SheetClose>
            <Button
              variant='brand'
              form='user-form'
              type='submit'
              disabled={
                isSubmitting ||
                verificationActive ||
                !canSubmit ||
                !isTargetLoaded
              }
            >
              {isSubmitting ? t('Saving...') : t('Save changes')}
            </Button>
          </SheetFooter>
        </SheetContent>
      </Sheet>

      {currentRow && isTargetLoaded && loadedUser && (
        <UserQuotaDialog
          open={quotaDialogOpen && isTargetLoaded}
          onOpenChange={setQuotaDialogOpen}
          userId={loadedUser.id}
          currentQuota={currentQuotaRaw}
          currentLiveQuota={currentLiveQuota}
          onSuccess={refreshUserData}
        />
      )}
      {currentRow && isTargetLoaded && loadedUser && (
        <UserLedgerDialog
          open={ledgerOpen && isTargetLoaded}
          onOpenChange={setLedgerOpen}
          userId={loadedUser.id}
        />
      )}
      {currentRow && isTargetLoaded && loadedUser && (
        <UsersResetPasswordDialog
          open={resetPasswordOpen && isTargetLoaded}
          onOpenChange={setResetPasswordOpen}
          user={loadedUser}
        />
      )}
    </>
  )
}
