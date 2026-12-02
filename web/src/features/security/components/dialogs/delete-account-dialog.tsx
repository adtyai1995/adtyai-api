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
import { PasswordInput } from '@/components/password-input'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { SecureVerificationDialog } from '@/features/auth/secure-verification'
import {
  deleteUserAccount,
  getAccountDeletionPrecheck,
  sendAccountDeletionCode,
  type AccountDeletionPrecheck,
} from '@/features/profile/api'
import { useCountdown } from '@/hooks/use-countdown'
import { clearAuthenticatedClientState } from '@/lib/api'
import { handleServerError } from '@/lib/handle-server-error'

import { useAccountSecurity } from '../../hooks/use-account-security'

const DELETE_CONFIRM_COUNTDOWN_SECONDS = 5
const EMAIL_CODE_COOLDOWN_SECONDS = 60

function commissionStatusLabel(
  status: string,
  t: (key: string) => string
): string {
  switch (status.trim().toLowerCase()) {
    case 'pending':
      return t('Pending')
    case 'available':
      return t('Available')
    case 'covered':
      return t('Covered')
    case 'pending_coverage':
      return t('Pending coverage')
    case 'risk_held':
      return t('Under review')
    default:
      return status
  }
}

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
  const passwordId = useId()
  const twofaId = useId()
  const waiverId = useId()
  const [confirmation, setConfirmation] = useState('')
  const [code, setCode] = useState('')
  const [password, setPassword] = useState('')
  const [twofaCode, setTwofaCode] = useState('')
  const [waiveAssets, setWaiveAssets] = useState(false)
  const [precheck, setPrecheck] = useState<AccountDeletionPrecheck | null>(null)
  const [precheckLoading, setPrecheckLoading] = useState(false)
  const [precheckError, setPrecheckError] = useState(false)
  const [sendingCode, setSendingCode] = useState(false)
  const [countdown, setCountdown] = useState(DELETE_CONFIRM_COUNTDOWN_SECONDS)
  const {
    secondsLeft: emailCooldownSeconds,
    isActive: isEmailCooldownActive,
    start: startEmailCooldown,
    reset: resetEmailCooldown,
  } = useCountdown({ initialSeconds: EMAIL_CODE_COOLDOWN_SECONDS })
  const codeAbortRef = useRef<AbortController | null>(null)
  const precheckAbortRef = useRef<AbortController | null>(null)
  const security = useAccountSecurity()
  const cancel = security.cancel

  const abortCodeRequest = useCallback(() => {
    codeAbortRef.current?.abort()
    codeAbortRef.current = null
    setSendingCode(false)
  }, [])

  const loadPrecheck = useCallback(() => {
    precheckAbortRef.current?.abort()
    const controller = new AbortController()
    precheckAbortRef.current = controller
    setPrecheckLoading(true)
    setPrecheckError(false)
    void getAccountDeletionPrecheck(controller.signal)
      .then((data) => {
        if (!controller.signal.aborted) {
          setPrecheck(data)
          setPrecheckError(false)
        }
      })
      .catch(() => {
        if (!controller.signal.aborted) {
          setPrecheck(null)
          setPrecheckError(true)
        }
      })
      .finally(() => {
        if (!controller.signal.aborted) {
          setPrecheckLoading(false)
        }
      })
  }, [])

  useEffect(() => {
    setConfirmation('')
    setCode('')
    setPassword('')
    setTwofaCode('')
    setWaiveAssets(false)
    setPrecheck(null)
    setPrecheckError(false)
    resetEmailCooldown()
    if (!props.open) {
      precheckAbortRef.current?.abort()
      precheckAbortRef.current = null
      setPrecheckLoading(false)
      abortCodeRequest()
      cancel()
      setCountdown(DELETE_CONFIRM_COUNTDOWN_SECONDS)
      return
    }
    loadPrecheck()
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
      precheckAbortRef.current?.abort()
      precheckAbortRef.current = null
      window.clearInterval(timer)
    }
  }, [
    props.open,
    props.username,
    security.sessionKey,
    cancel,
    abortCodeRequest,
    resetEmailCooldown,
    loadPrecheck,
  ])

  useEffect(
    () => () => {
      precheckAbortRef.current?.abort()
      precheckAbortRef.current = null
      abortCodeRequest()
      cancel()
    },
    [abortCodeRequest, cancel]
  )

  const handleOpenChange = (open: boolean) => {
    if (!open && (security.pending || security.showVerification)) return
    if (!open) {
      precheckAbortRef.current?.abort()
      precheckAbortRef.current = null
      abortCodeRequest()
      resetEmailCooldown()
      security.cancel()
      setConfirmation('')
      setCode('')
      setPassword('')
      setTwofaCode('')
      setWaiveAssets(false)
      setPrecheck(null)
      setPrecheckError(false)
      setCountdown(DELETE_CONFIRM_COUNTDOWN_SECONDS)
    }
    props.onOpenChange(open)
  }

  const isFallbackMode = precheck?.verification_mode === 'password_2fa_fallback'
  const isBlocked = precheck !== null && !precheck.can_delete
  const isPrecheckUnavailable = precheck === null
  const inputsDisabled =
    security.pending || precheckLoading || isBlocked || isPrecheckUnavailable
  const waiverRequired = Boolean(precheck?.waiver_required)
  const twofaRequired = Boolean(isFallbackMode && precheck?.twofa_required)
  const verificationReady = isFallbackMode
    ? password.trim() !== '' && (!twofaRequired || twofaCode.trim().length >= 6)
    : code.trim() !== ''
  const canConfirm =
    !precheckLoading &&
    precheck !== null &&
    !isBlocked &&
    countdown === 0 &&
    confirmation === props.username &&
    verificationReady &&
    (!waiverRequired || waiveAssets) &&
    !security.pending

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
    if (!canConfirm) {
      return
    }
    const result = await security.run(async (signal) => {
      const proof = await security.verify(
        { scope: 'account.delete', title: t('Delete Account') },
        signal
      )
      if (!isFallbackMode && !waiverRequired) {
        return deleteUserAccount(proof, code.trim(), signal)
      }
      return deleteUserAccount(
        proof,
        {
          verificationCode: isFallbackMode ? '' : code.trim(),
          password: isFallbackMode ? password : '',
          twofaCode: twofaRequired ? twofaCode.trim() : '',
          waiveAssets: waiverRequired ? waiveAssets : false,
        },
        signal
      )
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

  const commissionEntries = Object.entries(
    precheck?.commissions_by_status ?? {}
  ).filter(([, amount]) => Number(amount) > 0)
  const pendingNegativeAmount =
    Number(precheck?.pending_negative_usd ?? 0) > 0
      ? precheck?.pending_negative_usd
      : undefined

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
        disabled={!canConfirm}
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
        {precheckError && !precheckLoading && (
          <Alert variant='destructive'>
            <AlertTriangle className='size-4' />
            <AlertDescription className='flex items-center justify-between gap-2'>
              <span>
                {t(
                  'Failed to check account deletion eligibility. Please retry.'
                )}
              </span>
              <Button
                type='button'
                size='sm'
                variant='outline'
                onClick={loadPrecheck}
              >
                {t('Retry')}
              </Button>
            </AlertDescription>
          </Alert>
        )}
        {isBlocked && (
          <Alert variant='destructive'>
            <AlertTriangle className='size-4' />
            <AlertDescription>
              {precheck?.block_reason
                ? t(precheck.block_reason)
                : t('This account currently cannot be deleted.')}
            </AlertDescription>
          </Alert>
        )}
        {precheck?.has_active_led_team && (
          <Alert>
            <AlertDescription>
              {t(
                'Closing your team locks remaining team balance ({{amount}} USD) until settled. Close or settle the team before deleting your account.',
                { amount: precheck.team_locked_balance_usd }
              )}
            </AlertDescription>
          </Alert>
        )}
        {waiverRequired && (
          <div className='border-destructive/40 bg-destructive/5 space-y-2 rounded-md border p-3 text-sm'>
            <p className='font-medium'>
              {t('Remaining balance and commission waiver required')}
            </p>
            <p className='text-muted-foreground text-xs'>
              {t('Personal balance: {{amount}} USD', {
                amount: precheck?.personal_balance_usd ?? '0',
              })}
              {commissionEntries.length > 0 &&
                ` · ${commissionEntries
                  .map(
                    ([status, amt]) =>
                      `${commissionStatusLabel(status, t)}: $${amt}`
                  )
                  .join(', ')}`}
              {pendingNegativeAmount &&
                ` · ${t('Pending negative offset: {{amount}} USD', {
                  amount: pendingNegativeAmount,
                })}`}
            </p>
            <div className='flex items-start gap-2 pt-1'>
              <Checkbox
                id={waiverId}
                checked={waiveAssets}
                disabled={security.pending}
                onCheckedChange={(checked) => setWaiveAssets(checked === true)}
              />
              <Label
                htmlFor={waiverId}
                className='cursor-pointer text-xs leading-snug font-normal'
              >
                {t(
                  'I confirm that I waive all remaining personal balance and unpaid commissions upon deleting this account.'
                )}
              </Label>
            </div>
          </div>
        )}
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
            disabled={inputsDisabled}
            placeholder={props.username}
            autoComplete='off'
          />
        </div>
        {isFallbackMode ? (
          <div className='space-y-3'>
            <p className='text-muted-foreground text-xs'>
              {t(
                'Email confirmation is unavailable for this account. Confirm with your password and two-factor code if enabled.'
              )}
            </p>
            <div className='space-y-2'>
              <Label htmlFor={passwordId}>{t('Password')}</Label>
              <PasswordInput
                id={passwordId}
                value={password}
                onChange={(event) => setPassword(event.target.value)}
                disabled={inputsDisabled}
                autoComplete='current-password'
              />
            </div>
            {twofaRequired && (
              <div className='space-y-2'>
                <Label htmlFor={twofaId}>{t('Authenticator code')}</Label>
                <Input
                  id={twofaId}
                  value={twofaCode}
                  onChange={(event) => setTwofaCode(event.target.value)}
                  disabled={inputsDisabled}
                  autoComplete='one-time-code'
                  maxLength={9}
                />
              </div>
            )}
          </div>
        ) : (
          <div className='space-y-2'>
            <Label htmlFor={codeId}>{t('Email confirmation code')}</Label>
            <div className='flex gap-2'>
              <Input
                id={codeId}
                value={code}
                onChange={(event) => setCode(event.target.value)}
                disabled={inputsDisabled}
                autoComplete='one-time-code'
                className='min-w-0 flex-1'
              />
              <Button
                type='button'
                variant='outline'
                disabled={
                  sendingCode || isEmailCooldownActive || inputsDisabled
                }
                onClick={handleSendCode}
              >
                {isEmailCooldownActive
                  ? t('Resend ({{seconds}}s)', {
                      seconds: emailCooldownSeconds,
                    })
                  : t('Send code')}
              </Button>
            </div>
            <p className='text-muted-foreground text-sm'>
              {t('Enter the code sent to your email. It can be used once.')}
            </p>
          </div>
        )}
      </ConfirmDialog>
      <SecureVerificationDialog {...security.verificationDialogProps} />
    </>
  )
}
