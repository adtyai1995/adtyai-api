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
import { AlertTriangle } from 'lucide-react'
import { useCallback, useEffect, useId, useRef, useState } from 'react'
import { Trans, useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { SecureVerificationDialog } from '@/features/auth/secure-verification'
import {
  deleteUserAccount,
  sendAccountDeletionCode,
} from '@/features/profile/api'
import { useCountdown } from '@/hooks/use-countdown'
import { clearAuthenticatedClientState } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'

import { useAccountSecurity } from '../../hooks/use-account-security'

const DELETE_CONFIRM_COUNTDOWN_SECONDS = 5
const EMAIL_CODE_COOLDOWN_SECONDS = 60

interface DeleteAccountDialogProps {
  open: boolean
  onOpenChange: (open: boolean) => void
  username: string
}

export function DeleteAccountDialog(props: DeleteAccountDialogProps) {
  const { t } = useTranslation()
  const navigate = useNavigate()
  const queryClient = useQueryClient()
  const confirmationId = useId()
  const codeId = useId()
  const [confirmation, setConfirmation] = useState('')
  const [code, setCode] = useState('')
  const [sendingCode, setSendingCode] = useState(false)
  const [countdown, setCountdown] = useState(DELETE_CONFIRM_COUNTDOWN_SECONDS)
  const {
    secondsLeft: emailCooldownSeconds,
    isActive: isEmailCooldownActive,
    start: startEmailCooldown,
    reset: resetEmailCooldown,
  } = useCountdown({ initialSeconds: EMAIL_CODE_COOLDOWN_SECONDS })
  const codeAbortRef = useRef<AbortController | null>(null)
  const security = useAccountSecurity()
  const cancel = security.cancel

  const abortCodeRequest = useCallback(() => {
    codeAbortRef.current?.abort()
    codeAbortRef.current = null
    setSendingCode(false)
  }, [])

  useEffect(() => {
    setConfirmation('')
    setCode('')
    resetEmailCooldown()
    if (!props.open) {
      abortCodeRequest()
      cancel()
      setCountdown(DELETE_CONFIRM_COUNTDOWN_SECONDS)
      return
    }
    setCountdown(DELETE_CONFIRM_COUNTDOWN_SECONDS)
    const timer = window.setInterval(() => {
      setCountdown((prev) => {
        if (prev <= 1) {
          window.clearInterval(timer)
          return 0
        }
        return prev - 1
      })
    }, 1000)
    return () => {
      window.clearInterval(timer)
    }
  }, [
    props.open,
    props.username,
    security.sessionKey,
    cancel,
    abortCodeRequest,
    resetEmailCooldown,
  ])

  useEffect(
    () => () => {
      abortCodeRequest()
      cancel()
    },
    [abortCodeRequest, cancel]
  )

  const handleOpenChange = (open: boolean) => {
    if (!open) {
      abortCodeRequest()
      resetEmailCooldown()
      security.cancel()
      setConfirmation('')
      setCode('')
      setCountdown(DELETE_CONFIRM_COUNTDOWN_SECONDS)
    }
    props.onOpenChange(open)
  }

  const handleSendCode = () => {
    if (sendingCode || isEmailCooldownActive || security.pending) return
    abortCodeRequest()
    const controller = new AbortController()
    codeAbortRef.current = controller
    setSendingCode(true)
    void sendAccountDeletionCode(controller.signal)
      .then(() => {
        if (controller.signal.aborted) return
        startEmailCooldown()
        toast.success(t('Code sent'))
      })
      .catch((err) => {
        if (controller.signal.aborted) return
        handleServerError(err, t('Failed to send email'))
      })
      .finally(() => {
        if (codeAbortRef.current === controller) {
          codeAbortRef.current = null
          setSendingCode(false)
        }
      })
  }

  const handleDelete = async () => {
    if (
      countdown > 0 ||
      confirmation !== props.username ||
      code.trim() === ''
    ) {
      return
    }
    const result = await security.run(async (signal) => {
      const proof = await security.verify(
        { scope: 'account.delete', title: t('Delete Account') },
        signal
      )
      return deleteUserAccount(proof, code.trim(), signal)
    })
    if (!result) return
    toast.success(t('Account deleted successfully'))
    props.onOpenChange(false)
    clearAuthenticatedClientState(queryClient)
    void navigate({ to: '/sign-in', replace: true })
  }

  let confirmText = t('Delete Account')
  if (security.pending) {
    confirmText = t('Deleting...')
  } else if (countdown > 0) {
    confirmText = t('Delete Account ({{seconds}}s)', { seconds: countdown })
  }

  return (
    <>
      <ConfirmDialog
        open={props.open && !security.showVerification}
        onOpenChange={handleOpenChange}
        title={t('Delete Account')}
        desc={t(
          'Closing your account revokes active sessions and tokens after unsettled obligations are cleared. Historical order, financial, and audit records are retained as required.'
        )}
        confirmText={confirmText}
        destructive
        disabled={
          countdown > 0 ||
          confirmation !== props.username ||
          code.trim() === '' ||
          security.pending
        }
        isLoading={security.pending}
        handleConfirm={handleDelete}
      >
        <Alert variant='destructive'>
          <AlertTriangle className='size-4' />
          <AlertDescription>
            {t(
              'Warning: Account closure cannot be undone. Order, financial, and audit records are retained.'
            )}
          </AlertDescription>
        </Alert>
        <div className='space-y-2'>
          <Label htmlFor={confirmationId}>
            <Trans
              t={t}
              i18nKey='Type <username/> to confirm'
              components={{ username: <strong>{props.username}</strong> }}
            />
          </Label>
          <Input
            id={confirmationId}
            type='text'
            value={confirmation}
            onChange={(event) => setConfirmation(event.target.value)}
            disabled={security.pending}
            placeholder={props.username}
            autoComplete='off'
          />
        </div>
        <div className='space-y-2'>
          <Label htmlFor={codeId}>{t('Email confirmation code')}</Label>
          <div className='flex gap-2'>
            <Input
              id={codeId}
              value={code}
              onChange={(event) => setCode(event.target.value)}
              disabled={security.pending}
              autoComplete='one-time-code'
              className='min-w-0 flex-1'
            />
            <Button
              type='button'
              variant='outline'
              disabled={
                sendingCode || isEmailCooldownActive || security.pending
              }
              onClick={handleSendCode}
            >
              {isEmailCooldownActive
                ? t('Resend ({{seconds}}s)', { seconds: emailCooldownSeconds })
                : t('Send code')}
            </Button>
          </div>
          <p className='text-muted-foreground text-sm'>
            {t('Enter the code sent to your email. It can be used once.')}
          </p>
        </div>
      </ConfirmDialog>
      <SecureVerificationDialog {...security.verificationDialogProps} />
    </>
  )
}
