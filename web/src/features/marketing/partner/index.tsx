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
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useRouter } from '@tanstack/react-router'
import { CheckCircle2, Clock, Gift, Globe, Info, Loader2 } from 'lucide-react'
import {
  useCallback,
  useEffect,
  useRef,
  useState,
  useSyncExternalStore,
  type FormEvent,
  type ReactNode,
} from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { PublicLayout } from '@/components/layout'
import { PasswordInput } from '@/components/password-input'
import {
  PasswordConfirmationStatus,
  PasswordStrength,
} from '@/components/password-strength'
import { Turnstile } from '@/components/turnstile'
import { Alert, AlertDescription, AlertTitle } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from '@/components/ui/card'
import { Input } from '@/components/ui/input'
import {
  InputGroup,
  InputGroupAddon,
  InputGroupInput,
  InputGroupText,
} from '@/components/ui/input-group'
import { Label } from '@/components/ui/label'
import {
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Skeleton } from '@/components/ui/skeleton'
import { Textarea } from '@/components/ui/textarea'
import { NotFoundError } from '@/features/errors/not-found-error'
import { useCountdown } from '@/hooks/use-countdown'
import { useStatus } from '@/hooks/use-status'
import { handleServerError } from '@/lib/handle-server-error'
import { subsiteDocument } from '@/lib/subsite-document'

import {
  getPartnerPublicConfig,
  partnerQueryKeys,
  recordPartnerClick,
  sendPartnerEmailCode,
  submitPartnerLead,
  type PartnerContactChannel,
  type PartnerLeadResult,
} from './api'
import { PartnerSubmittedCard } from './partner-submitted-card'
import { PartnerTiersCard } from './partner-tiers-card'
import {
  formatRatePercent,
  isValidOptionalSubdomain,
  isValidOwnerDisplayName,
  isValidOwnerEmail,
  isValidOwnerPassword,
  isValidOwnerUsername,
  PARTNER_EMAIL_CODE_COUNTDOWN,
  PARTNER_OWNER_DISPLAY_NAME_MAX_LENGTH,
  PARTNER_OWNER_EMAIL_MAX_LENGTH,
  readInitialPartnerRef,
  readOrCreatePartnerDeviceHash,
} from './partner-utils'

function usePartnerRefParam(): string {
  const router = useRouter({ warn: false })
  const subscribe = useCallback(
    (onStoreChange: () => void) => {
      const unsubResolved = router?.subscribe?.('onResolved', onStoreChange)
      const unsubLoad = router?.subscribe?.('onLoad', onStoreChange)
      if (typeof window !== 'undefined') {
        window.addEventListener('popstate', onStoreChange)
      }
      return () => {
        unsubResolved?.()
        unsubLoad?.()
        if (typeof window !== 'undefined') {
          window.removeEventListener('popstate', onStoreChange)
        }
      }
    },
    [router]
  )
  const getSnapshot = useCallback(() => {
    const search = router?.state?.location?.search as
      | Record<string, unknown>
      | undefined
    if (search && typeof search.ref === 'string') {
      return search.ref.trim()
    }
    return readInitialPartnerRef()
  }, [router])
  return useSyncExternalStore(subscribe, getSnapshot, () => '')
}

/** Public reseller subsite partnership landing and self-serve application page (main site only). */
export function PartnerProgram() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const { status } = useStatus()
  const isSubsite = Boolean(subsiteDocument() || status?.adty_site)

  const routeRef = usePartnerRefParam()
  const [ownerUsername, setOwnerUsername] = useState('')
  const [ownerPassword, setOwnerPassword] = useState('')
  const [confirmPassword, setConfirmPassword] = useState('')
  const [ownerEmail, setOwnerEmail] = useState('')
  const [verificationCode, setVerificationCode] = useState('')
  const [ownerDisplayName, setOwnerDisplayName] = useState('')

  const [desiredSiteName, setDesiredSiteName] = useState('')
  const [desiredSubdomain, setDesiredSubdomain] = useState('')
  const [contactName, setContactName] = useState('')
  const [contactChannel, setContactChannel] =
    useState<PartnerContactChannel>('telegram')
  const [contactValue, setContactValue] = useState('')
  const [estimatedVolume, setEstimatedVolume] = useState('')
  const [note, setNote] = useState('')
  const [turnstileToken, setTurnstileToken] = useState('')
  const [turnstileWidgetKey, setTurnstileWidgetKey] = useState(0)
  const [submittedLead, setSubmittedLead] = useState<PartnerLeadResult | null>(
    null
  )
  const [submittedEmail, setSubmittedEmail] = useState('')
  const [linkedCode, setLinkedCode] = useState<string>()
  const linkClick = useRef<{ code: string; request: Promise<void> } | null>(
    null
  )

  // Serialize clicks when switching invitations so an older response cannot
  // overwrite the latest signed cookie. Submission awaits the same request.
  const confirmLink = useCallback((code: string) => {
    if (linkClick.current?.code === code) return linkClick.current.request
    const previous = linkClick.current?.request ?? Promise.resolve()
    const request = previous
      .catch(() => {})
      .then(() => recordPartnerClick(code))
    linkClick.current = { code, request }
    return request
  }, [])

  const {
    secondsLeft,
    isActive: isCodeCooldown,
    start: startCodeCooldown,
    reset: resetCodeCooldown,
  } = useCountdown({ initialSeconds: PARTNER_EMAIL_CODE_COUNTDOWN })

  const publicConfig = useQuery({
    queryKey: partnerQueryKeys.publicConfig,
    queryFn: getPartnerPublicConfig,
    enabled: !isSubsite,
    staleTime: 0,
    meta: { errorToast: false },
  })

  useEffect(() => {
    if (isSubsite || !routeRef) return
    let current = true
    void confirmLink(routeRef).then(
      () => {
        if (current) setLinkedCode(routeRef)
      },
      () => {
        if (current) linkClick.current = null
      }
    )
    return () => {
      current = false
    }
  }, [confirmLink, routeRef, isSubsite])

  const data = publicConfig.data
  const signedCode = linkedCode ?? data?.referral_code ?? ''
  const referralCode = routeRef || signedCode
  const invitationLinked =
    signedCode !== '' && signedCode.toUpperCase() === referralCode.toUpperCase()
  const emailVerificationEnabled = Boolean(data?.email_verification_enabled)
  const turnstileRequired = Boolean(
    data?.turnstile_check && data?.turnstile_site_key
  )
  const turnstileReady = !turnstileRequired || Boolean(turnstileToken)
  const rootDomain = data?.root_domain?.trim() ?? ''

  function resetTurnstileWidget() {
    if (!turnstileRequired) return
    setTurnstileToken('')
    setTurnstileWidgetKey((current) => current + 1)
  }

  const sendCodeMutation = useMutation({
    mutationFn: () =>
      sendPartnerEmailCode(
        ownerEmail.trim(),
        turnstileRequired ? turnstileToken : undefined
      ),
    onSuccess: () => {
      startCodeCooldown(PARTNER_EMAIL_CODE_COUNTDOWN)
      resetTurnstileWidget()
      toast.success(t('Verification email sent'))
    },
    onError: (error) => {
      handleServerError(error, t('Failed to send verification email'))
      resetTurnstileWidget()
    },
  })

  const submitMutation = useMutation({
    mutationFn: async () => {
      if (routeRef) await confirmLink(routeRef)
      const deviceHash = readOrCreatePartnerDeviceHash()
      return submitPartnerLead(
        {
          owner_username: ownerUsername.trim(),
          owner_password: ownerPassword,
          owner_email: ownerEmail.trim(),
          verification_code: emailVerificationEnabled
            ? verificationCode.trim()
            : undefined,
          owner_display_name: ownerDisplayName.trim(),
          desired_site_name: desiredSiteName.trim(),
          desired_subdomain: desiredSubdomain.trim().toLowerCase(),
          contact_name: contactName.trim(),
          contact_channel: contactChannel,
          contact_value: contactValue.trim(),
          estimated_volume: estimatedVolume.trim(),
          note: note.trim(),
          referral_code: referralCode.trim(),
          device_hash: deviceHash || undefined,
        },
        turnstileRequired ? turnstileToken : undefined
      )
    },
    onSuccess: (result) => {
      setSubmittedEmail(ownerEmail.trim())
      setSubmittedLead(result)
      setOwnerPassword('')
      setConfirmPassword('')
      setVerificationCode('')
      linkClick.current = null
      setLinkedCode('')
      resetCodeCooldown()
      resetTurnstileWidget()
      toast.success(t('Partner application submitted'))
      void queryClient.invalidateQueries({
        queryKey: partnerQueryKeys.publicConfig,
      })
    },
    onError: (error) => {
      linkClick.current = null
      handleServerError(error, t('Failed to submit partner application'))
      resetTurnstileWidget()
    },
  })

  if (isSubsite) {
    return <NotFoundError />
  }

  const ratePercent =
    data !== undefined ? formatRatePercent(data.default_rate_percent) : null
  const freezeDays = data?.freeze_days ?? 0
  const channelOptions: { value: PartnerContactChannel; label: string }[] = [
    { value: 'telegram', label: t('Telegram') },
    { value: 'wechat', label: t('WeChat') },
    { value: 'email', label: t('Email') },
    { value: 'other', label: t('Other') },
  ]

  let referralHighlightBody = t(
    'Refer other reseller subsite partners and earn a permanent commission on their supply cost, settled automatically every hour.'
  )
  if (ratePercent !== null && freezeDays > 0) {
    referralHighlightBody = t(
      'Refer other reseller subsite partners and earn a permanent commission on their supply cost (default {{rate}}%, varies by tier), settled hourly with a {{days}}-day freeze period.',
      { rate: ratePercent, days: freezeDays }
    )
  } else if (ratePercent !== null) {
    referralHighlightBody = t(
      'Refer other reseller subsite partners and earn a permanent {{rate}}% commission on their supply cost, settled automatically every hour.',
      { rate: ratePercent }
    )
  }

  const highlights = [
    {
      icon: Globe,
      title: t('White-label Brand & Custom Domain'),
      body: t(
        'Operate your own independent API storefront with custom domain binding, brand logo, legal pages, and flexible 1.0x–10.0x retail markup pricing.'
      ),
    },
    {
      icon: Clock,
      title: t('Hourly Automated Settlement'),
      body: t(
        'Supply costs and retail margins settle automatically every hour based on actual paid usage, keeping your earnings and margin balances transparent and predictable.'
      ),
    },
    {
      icon: Gift,
      title: t('Permanent Partner Referral Rewards'),
      body: referralHighlightBody,
    },
  ]

  function handleSendVerificationCode() {
    if (!isValidOwnerEmail(ownerEmail)) {
      toast.error(t('Please enter a valid email address'))
      return
    }
    if (turnstileRequired && !turnstileToken) {
      toast.error(t('Please complete the verification challenge'))
      return
    }
    sendCodeMutation.mutate()
  }

  function handleSubmit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault()
    if (submitMutation.isPending || sendCodeMutation.isPending) {
      return
    }
    if (!isValidOwnerUsername(ownerUsername)) {
      toast.error(
        t('Owner username must be 3 to 20 characters and cannot contain @')
      )
      return
    }
    if (!isValidOwnerDisplayName(ownerDisplayName)) {
      toast.error(t('Owner display name must be at most 20 characters'))
      return
    }
    if (!isValidOwnerPassword(ownerPassword)) {
      toast.error(t('Password must contain between 8 and 128 characters.'))
      return
    }
    if (ownerPassword !== confirmPassword) {
      toast.error(t('Passwords do not match'))
      return
    }
    if (!isValidOwnerEmail(ownerEmail)) {
      toast.error(t('Please enter a valid email address'))
      return
    }
    if (emailVerificationEnabled && !verificationCode.trim()) {
      toast.error(t('Please enter the verification code'))
      return
    }
    if (!isValidOptionalSubdomain(desiredSubdomain)) {
      toast.error(
        t(
          'Subdomain may only contain lowercase letters, digits, and hyphens, and cannot start or end with a hyphen'
        )
      )
      return
    }
    if (!contactName.trim()) {
      toast.error(t('Please enter your contact name'))
      return
    }
    if (!contactValue.trim()) {
      toast.error(t('Please enter your contact handle or address'))
      return
    }
    if (turnstileRequired && !turnstileToken) {
      toast.error(t('Please complete the verification challenge'))
      return
    }
    submitMutation.mutate()
  }

  function handleSubmitAnother() {
    setSubmittedLead(null)
    setSubmittedEmail('')
    setOwnerUsername('')
    setOwnerPassword('')
    setConfirmPassword('')
    setOwnerEmail('')
    setVerificationCode('')
    setOwnerDisplayName('')
    setDesiredSiteName('')
    setDesiredSubdomain('')
    setContactName('')
    setContactChannel('telegram')
    setContactValue('')
    setEstimatedVolume('')
    setNote('')
    resetCodeCooldown()
    resetTurnstileWidget()
  }

  let contactPlaceholder: string
  switch (contactChannel) {
    case 'telegram':
      contactPlaceholder = t('e.g. @yourhandle')
      break
    case 'wechat':
      contactPlaceholder = t('e.g. your_wechat_id')
      break
    case 'email':
      contactPlaceholder = t('e.g. partner@company.com')
      break
    case 'other':
      contactPlaceholder = t('Phone, Discord, WhatsApp, etc.')
      break
  }

  let verificationCodeButtonContent: ReactNode = t('Send code')
  if (isCodeCooldown) {
    verificationCodeButtonContent = t('Resend ({{seconds}}s)', {
      seconds: secondsLeft,
    })
  } else if (sendCodeMutation.isPending) {
    verificationCodeButtonContent = (
      <Loader2 className='size-4 animate-spin' aria-hidden='true' />
    )
  }

  const trimmedUsername = ownerUsername.trim()
  const usernameInvalid =
    trimmedUsername !== '' && !isValidOwnerUsername(trimmedUsername)
  const displayNameInvalid =
    ownerDisplayName.trim() !== '' && !isValidOwnerDisplayName(ownerDisplayName)
  const emailTooLong = ownerEmail.trim().length > PARTNER_OWNER_EMAIL_MAX_LENGTH
  const subdomainInvalid =
    desiredSubdomain.trim() !== '' &&
    !isValidOptionalSubdomain(desiredSubdomain)
  const passwordMismatch =
    confirmPassword !== '' && ownerPassword !== confirmPassword

  return (
    <PublicLayout>
      <div className='mx-auto max-w-5xl space-y-12 py-6 sm:py-10'>
        <section className='space-y-5 text-center'>
          <Badge variant='secondary' className='px-3 py-1 text-xs'>
            {t('Reseller Partner Program')}
          </Badge>
          <h1 className='text-3xl font-semibold tracking-tight text-balance sm:text-4xl lg:text-5xl'>
            {t('Launch Your Own AI API Platform')}
          </h1>
          {publicConfig.isPending && (
            <Skeleton className='mx-auto h-6 w-96 max-w-full' aria-hidden />
          )}
          {!publicConfig.isPending && ratePercent !== null && (
            <p className='text-muted-foreground mx-auto max-w-2xl text-base leading-relaxed sm:text-lg'>
              {t(
                "Run a white-label reseller subsite under your own brand and domain with flexible 1.0x–10.0x markup pricing, automated hourly settlement, and {{rate}}% permanent partner referral commission on referred subsites' supply cost.",
                { rate: ratePercent }
              )}
            </p>
          )}
          {!publicConfig.isPending && ratePercent === null && (
            <p className='text-muted-foreground mx-auto max-w-2xl text-base leading-relaxed sm:text-lg'>
              {t(
                "Run a white-label reseller subsite under your own brand and domain with flexible 1.0x–10.0x markup pricing, automated hourly settlement, and permanent partner referral commission on referred subsites' supply cost."
              )}
            </p>
          )}
        </section>

        <section className='grid gap-4 md:grid-cols-3'>
          {highlights.map((item) => {
            const Icon = item.icon
            return (
              <Card key={item.title} className='h-full'>
                <CardHeader className='space-y-3'>
                  <div className='bg-primary/10 text-primary flex size-10 items-center justify-center rounded-lg'>
                    <Icon className='size-5' aria-hidden='true' />
                  </div>
                  <CardTitle className='text-base'>{item.title}</CardTitle>
                </CardHeader>
                <CardContent className='text-muted-foreground text-sm leading-relaxed'>
                  {item.body}
                </CardContent>
              </Card>
            )
          })}
        </section>

        {!publicConfig.isPending &&
          !publicConfig.isError &&
          (data?.tiers?.length ?? 0) > 0 && (
            <PartnerTiersCard tiers={data?.tiers ?? []} />
          )}

        <section className='mx-auto max-w-2xl'>
          {publicConfig.isPending && (
            <Card>
              <CardHeader className='space-y-2'>
                <Skeleton className='h-6 w-52' aria-hidden />
                <Skeleton className='h-4 w-80 max-w-full' aria-hidden />
              </CardHeader>
              <CardContent className='space-y-4'>
                <Skeleton className='h-10 w-full' aria-hidden />
                <Skeleton className='h-10 w-full' aria-hidden />
                <Skeleton className='h-24 w-full' aria-hidden />
                <Skeleton className='h-10 w-full' aria-hidden />
              </CardContent>
            </Card>
          )}

          {publicConfig.isError && (
            <ErrorState onRetry={() => void publicConfig.refetch()} />
          )}

          {!publicConfig.isPending &&
            !publicConfig.isError &&
            submittedLead && (
              <PartnerSubmittedCard
                result={submittedLead}
                submittedEmail={submittedEmail}
                onSubmitAnother={handleSubmitAnother}
              />
            )}

          {!publicConfig.isPending &&
            !publicConfig.isError &&
            !submittedLead && (
              <Card>
                <CardHeader className='space-y-1.5'>
                  <CardTitle className='text-xl'>
                    {t('Apply to Become a Partner')}
                  </CardTitle>
                  <CardDescription>
                    {t(
                      'Set up your dedicated site owner account and provide your preferred site and contact details. Your subsite will be provisioned upon administrator approval.'
                    )}
                  </CardDescription>
                </CardHeader>
                <CardContent className='space-y-6'>
                  {data && !data.enabled && (
                    <Alert>
                      <Info className='size-4' aria-hidden='true' />
                      <AlertTitle>{t('Onboarding by Review')}</AlertTitle>
                      <AlertDescription>
                        {t(
                          'Automated reseller onboarding is not currently open, but you can still submit your partnership inquiry below and our team will reach out.'
                        )}
                      </AlertDescription>
                    </Alert>
                  )}

                  <form onSubmit={handleSubmit} className='space-y-6'>
                    <fieldset className='space-y-4'>
                      <legend className='border-border w-full border-b pb-2 text-sm font-semibold'>
                        {t('Site Owner Account')}
                      </legend>

                      <div className='grid gap-4 sm:grid-cols-2'>
                        <div className='space-y-2'>
                          <Label htmlFor='partner-owner-username' required>
                            {t('Owner Login Username')}
                          </Label>
                          <Input
                            id='partner-owner-username'
                            required
                            minLength={3}
                            maxLength={20}
                            autoComplete='username'
                            placeholder={t('3–20 characters, no @')}
                            aria-invalid={usernameInvalid}
                            value={ownerUsername}
                            onChange={(event) =>
                              setOwnerUsername(event.target.value)
                            }
                            className='h-10'
                          />
                          {usernameInvalid && (
                            <p
                              role='alert'
                              className='text-destructive text-xs'
                            >
                              {t(
                                'Owner username must be 3 to 20 characters and cannot contain @'
                              )}
                            </p>
                          )}
                        </div>

                        <div className='space-y-2'>
                          <Label htmlFor='partner-owner-display-name'>
                            {t('Owner Display Name')}
                          </Label>
                          <Input
                            id='partner-owner-display-name'
                            maxLength={PARTNER_OWNER_DISPLAY_NAME_MAX_LENGTH}
                            placeholder={t('Optional display name')}
                            aria-invalid={displayNameInvalid}
                            value={ownerDisplayName}
                            onChange={(event) =>
                              setOwnerDisplayName(event.target.value)
                            }
                            className='h-10'
                          />
                          {displayNameInvalid && (
                            <p
                              role='alert'
                              className='text-destructive text-xs'
                            >
                              {t(
                                'Owner display name must be at most 20 characters'
                              )}
                            </p>
                          )}
                        </div>
                      </div>

                      <div className='space-y-2'>
                        <Label htmlFor='partner-owner-password' required>
                          {t('Login Password')}
                        </Label>
                        <PasswordInput
                          id='partner-owner-password'
                          required
                          autoComplete='new-password'
                          placeholder={t('Enter password (8–128 characters)')}
                          aria-describedby='partner-owner-password-strength'
                          value={ownerPassword}
                          onChange={(event) =>
                            setOwnerPassword(event.target.value)
                          }
                          className='[&_input]:h-10'
                        />
                        <PasswordStrength
                          id='partner-owner-password-strength'
                          value={ownerPassword}
                          quietWhenEmpty
                        />
                      </div>

                      <div className='space-y-2'>
                        <Label
                          htmlFor='partner-owner-confirm-password'
                          required
                        >
                          {t('Confirm password')}
                        </Label>
                        <PasswordInput
                          id='partner-owner-confirm-password'
                          required
                          autoComplete='new-password'
                          placeholder={t('Confirm password')}
                          aria-invalid={passwordMismatch}
                          aria-describedby='partner-owner-password-confirmation'
                          value={confirmPassword}
                          onChange={(event) =>
                            setConfirmPassword(event.target.value)
                          }
                          className='[&_input]:h-10'
                        />
                        <PasswordConfirmationStatus
                          id='partner-owner-password-confirmation'
                          password={ownerPassword}
                          confirmation={confirmPassword}
                        />
                      </div>

                      <div className='space-y-2'>
                        <Label htmlFor='partner-owner-email' required>
                          {t('Owner Email')}
                        </Label>
                        <Input
                          id='partner-owner-email'
                          type='email'
                          required
                          maxLength={PARTNER_OWNER_EMAIL_MAX_LENGTH}
                          autoComplete='email'
                          placeholder={t('name@example.com')}
                          aria-invalid={emailTooLong}
                          value={ownerEmail}
                          onChange={(event) =>
                            setOwnerEmail(event.target.value)
                          }
                          className='h-10'
                        />
                      </div>

                      {emailVerificationEnabled && (
                        <div className='space-y-2'>
                          <Label htmlFor='partner-verification-code' required>
                            {t('Email Verification Code')}
                          </Label>
                          <div className='flex items-center gap-2'>
                            <Input
                              id='partner-verification-code'
                              required
                              maxLength={16}
                              autoComplete='one-time-code'
                              placeholder={t('Verification code')}
                              value={verificationCode}
                              onChange={(event) =>
                                setVerificationCode(event.target.value)
                              }
                              className='h-10 flex-1'
                            />
                            <Button
                              type='button'
                              variant='outline'
                              className='h-10 shrink-0'
                              disabled={
                                submitMutation.isPending ||
                                sendCodeMutation.isPending ||
                                isCodeCooldown ||
                                !ownerEmail.trim() ||
                                !turnstileReady
                              }
                              onClick={handleSendVerificationCode}
                            >
                              {verificationCodeButtonContent}
                            </Button>
                          </div>
                          {turnstileRequired && !turnstileToken && (
                            <p className='text-muted-foreground text-xs'>
                              {t(
                                'Complete the verification challenge below before sending the verification code or submitting.'
                              )}
                            </p>
                          )}
                        </div>
                      )}
                    </fieldset>

                    <fieldset className='space-y-4'>
                      <legend className='border-border w-full border-b pb-2 text-sm font-semibold'>
                        {t('Site & Contact Details')}
                      </legend>

                      <div className='grid gap-4 sm:grid-cols-2'>
                        <div className='space-y-2'>
                          <Label htmlFor='partner-desired-site-name'>
                            {t('Desired Site Name')}
                          </Label>
                          <Input
                            id='partner-desired-site-name'
                            maxLength={40}
                            placeholder={t('Optional brand or site name')}
                            value={desiredSiteName}
                            onChange={(event) =>
                              setDesiredSiteName(event.target.value)
                            }
                            className='h-10'
                          />
                        </div>

                        <div className='space-y-2'>
                          <Label htmlFor='partner-desired-subdomain'>
                            {t('Desired Subdomain')}
                          </Label>
                          {rootDomain ? (
                            <InputGroup className='h-10'>
                              <InputGroupInput
                                id='partner-desired-subdomain'
                                maxLength={63}
                                autoComplete='off'
                                placeholder={t('e.g. studio')}
                                aria-invalid={subdomainInvalid}
                                value={desiredSubdomain}
                                onChange={(event) =>
                                  setDesiredSubdomain(
                                    event.target.value.toLowerCase()
                                  )
                                }
                              />
                              <InputGroupAddon align='inline-end'>
                                <InputGroupText className='font-mono text-xs'>
                                  .{rootDomain}
                                </InputGroupText>
                              </InputGroupAddon>
                            </InputGroup>
                          ) : (
                            <Input
                              id='partner-desired-subdomain'
                              maxLength={63}
                              autoComplete='off'
                              placeholder={t('Optional subdomain')}
                              aria-invalid={subdomainInvalid}
                              value={desiredSubdomain}
                              onChange={(event) =>
                                setDesiredSubdomain(
                                  event.target.value.toLowerCase()
                                )
                              }
                              className='h-10'
                            />
                          )}
                          {subdomainInvalid && (
                            <p
                              role='alert'
                              className='text-destructive text-xs'
                            >
                              {t(
                                'Subdomain may only contain lowercase letters, digits, and hyphens, and cannot start or end with a hyphen'
                              )}
                            </p>
                          )}
                        </div>
                      </div>

                      <div className='space-y-2'>
                        <Label htmlFor='partner-contact-name' required>
                          {t('Contact Name')}
                        </Label>
                        <Input
                          id='partner-contact-name'
                          required
                          maxLength={100}
                          placeholder={t('Your name or team name')}
                          value={contactName}
                          onChange={(event) =>
                            setContactName(event.target.value)
                          }
                          className='h-10'
                        />
                      </div>

                      <div className='grid gap-4 sm:grid-cols-[180px_minmax(0,1fr)]'>
                        <div className='space-y-2'>
                          <Label htmlFor='partner-contact-channel' required>
                            {t('Contact Channel')}
                          </Label>
                          <Select
                            items={channelOptions}
                            value={contactChannel}
                            onValueChange={(next) => {
                              if (
                                next === 'telegram' ||
                                next === 'wechat' ||
                                next === 'email' ||
                                next === 'other'
                              ) {
                                setContactChannel(next)
                              }
                            }}
                          >
                            <SelectTrigger
                              id='partner-contact-channel'
                              className='h-10 w-full'
                            >
                              <SelectValue />
                            </SelectTrigger>
                            <SelectContent alignItemWithTrigger={false}>
                              {channelOptions.map((item) => (
                                <SelectItem key={item.value} value={item.value}>
                                  {item.label}
                                </SelectItem>
                              ))}
                            </SelectContent>
                          </Select>
                        </div>

                        <div className='space-y-2'>
                          <Label htmlFor='partner-contact-value' required>
                            {t('Contact Handle / Address')}
                          </Label>
                          <Input
                            id='partner-contact-value'
                            required
                            maxLength={200}
                            placeholder={contactPlaceholder}
                            value={contactValue}
                            onChange={(event) =>
                              setContactValue(event.target.value)
                            }
                            className='h-10'
                          />
                        </div>
                      </div>

                      <div className='space-y-2'>
                        <Label htmlFor='partner-estimated-volume'>
                          {t('Estimated Monthly Volume')}
                        </Label>
                        <Input
                          id='partner-estimated-volume'
                          maxLength={128}
                          placeholder={t(
                            'e.g. $5,000–$20,000 / month (optional)'
                          )}
                          value={estimatedVolume}
                          onChange={(event) =>
                            setEstimatedVolume(event.target.value)
                          }
                          className='h-10'
                        />
                      </div>

                      <div className='space-y-2'>
                        <div className='flex items-center justify-between gap-2'>
                          <Label htmlFor='partner-note'>
                            {t('Additional Notes')}
                          </Label>
                          {note.length > 0 && (
                            <span className='text-muted-foreground text-xs tabular-nums'>
                              {note.length} / 1000
                            </span>
                          )}
                        </div>
                        <Textarea
                          id='partner-note'
                          rows={4}
                          maxLength={1000}
                          placeholder={t(
                            'Tell us about your users, target models, or launch plan (optional)'
                          )}
                          value={note}
                          onChange={(event) => setNote(event.target.value)}
                        />
                      </div>

                      {referralCode && (
                        <div className='space-y-2'>
                          <Label htmlFor='partner-referral-code'>
                            {t('Referral Code')}
                          </Label>
                          <Input
                            id='partner-referral-code'
                            readOnly
                            value={referralCode}
                            className='h-10'
                          />
                          {invitationLinked && (
                            <p className='text-muted-foreground flex items-center gap-1.5 text-xs'>
                              <CheckCircle2
                                className='text-success size-3.5 shrink-0'
                                aria-hidden='true'
                              />
                              {t('Partner referral invitation linked')}
                            </p>
                          )}
                        </div>
                      )}
                    </fieldset>

                    {turnstileRequired && (
                      <div className='pt-1'>
                        <Turnstile
                          key={turnstileWidgetKey}
                          siteKey={data?.turnstile_site_key ?? ''}
                          onVerify={setTurnstileToken}
                          onExpire={() => setTurnstileToken('')}
                        />
                      </div>
                    )}

                    <Button
                      type='submit'
                      variant='brand'
                      size='lg'
                      className='h-10 w-full justify-center gap-2'
                      disabled={
                        submitMutation.isPending ||
                        sendCodeMutation.isPending ||
                        !turnstileReady
                      }
                    >
                      {submitMutation.isPending && (
                        <Loader2
                          className='size-4 animate-spin'
                          aria-hidden='true'
                        />
                      )}
                      {t('Submit Partner Application')}
                    </Button>
                  </form>
                </CardContent>
              </Card>
            )}
        </section>
      </div>
    </PublicLayout>
  )
}
