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
import {
  useIsMutating,
  useMutation,
  useQueryClient,
} from '@tanstack/react-query'
import { useState, type ReactNode } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { sideDrawerContentClassName } from '@/components/drawer-layout'
import { EmptyState } from '@/components/empty-state'
import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { StatusBadge } from '@/components/status-badge'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import {
  Sheet,
  SheetContent,
  SheetDescription,
  SheetHeader,
  SheetTitle,
} from '@/components/ui/sheet'
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from '@/components/ui/table'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import {
  MAIN_TEAM_DISCOUNT_MAX,
  SUBSITE_TEAM_MULTIPLIER_MIN,
  TEAM_DISCOUNT_MAX,
  validTeamDiscount,
} from '@/features/teams/registration/discount'
import { setAuthQueryData, useAuthQuery } from '@/hooks/use-auth-query'
import { toContentLang } from '@/lib/adty-lang'
import { financialDisplayText } from '@/lib/finance-display'
import {
  formatQuota,
  formatTimestamp,
  formatTimestampToDate,
} from '@/lib/format'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { compareGroupNames } from '@/lib/group-name-order'
import { handleServerError } from '@/lib/handle-server-error'
import { getServerErrorStatus } from '@/lib/server-error-message'

import {
  getAdminTeam,
  listAdminTeamLedger,
  saveTeamPricing,
  TEAM_ADMIN_PAGE_SIZE,
  teamAdminKeys,
  type TeamAdminDetail,
  type TeamAdminScope,
  type TeamPricing,
} from '../api'
import {
  KEY_STATUS_LABELS,
  labelOf,
  LEDGER_TYPE_LABELS,
  MEMBER_STATUS_LABELS,
  TEAM_STATUS_LABELS,
  teamStatusVariant,
} from '../labels'

/**
 * Read-only team detail for Root or the site owner. Members and keys stay
 * managed by the team leader; only the team pricing is editable here.
 */
export function TeamDetailSheet(props: {
  scope: TeamAdminScope
  teamId: number | null
  closing?: boolean
  onOpenChange: (open: boolean) => void
}) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const [drafts, setDrafts] = useState(
    () => new Map<number, TeamPricingDraft>()
  )
  const draft = props.teamId == null ? undefined : drafts.get(props.teamId)
  const mutationKey = ['adty-team-pricing-save', props.scope, props.teamId]
  const saving = useIsMutating({ mutationKey, exact: true }) > 0
  function setDraft(value: TeamPricingDraft) {
    setDrafts((current) => new Map(current).set(value.teamId, value))
  }
  function discardDraft(id: number, version: number) {
    setDrafts((current) => {
      if (current.get(id)?.expectedVersion !== version) return current
      const next = new Map(current)
      next.delete(id)
      return next
    })
  }
  const open = props.teamId != null

  const detail = useAuthQuery({
    queryKey: teamAdminKeys.detail(props.scope, props.teamId ?? 0),
    queryFn: (context) =>
      getAdminTeam(props.scope, props.teamId ?? 0, context.signal),
    enabled: open,
    meta: { errorToast: false },
  })
  const team =
    !detail.isError && detail.data?.id === props.teamId
      ? detail.data
      : undefined

  const savePricing = useMutation({
    mutationKey,
    mutationFn: async (input: {
      scope: TeamAdminScope
      teamId: number
      siteId: number
      defaultPayRatio: string
      groupPayRatios: Record<string, string>
      expectedVersion: number
    }) => {
      const proof =
        input.scope === 'root'
          ? await verification.requestVerification({
              scope: 'adty.admin.pricing_policy',
              context: {
                action: 'team_agreement_price',
                target_id: input.teamId,
              },
              title: t('Confirm it is you'),
              description: t(
                'Updating team pricing requires a fresh verification.'
              ),
            })
          : await verification.requestVerification({
              scope: 'site.owner.manage',
              context: { action: 'team.discount', target: input.teamId },
              title: t('Confirm it is you'),
              description: t(
                'Updating team pricing requires a fresh verification.'
              ),
            })
      if (!proof?.proof_token) return false
      const pricing = await saveTeamPricing(
        input.scope,
        input.teamId,
        {
          default_pay_ratio: input.defaultPayRatio,
          group_pay_ratios: input.groupPayRatios,
          expected_version: input.expectedVersion,
        },
        proof.proof_token
      )
      return { ...input, pricing }
    },
    onSuccess: (result) => {
      const saved = result && typeof result !== 'boolean' ? result : null
      if (!saved) return
      if (
        saved.pricing.site_id !== saved.siteId ||
        saved.pricing.team_id !== saved.teamId
      ) {
        handleServerError(new Error(t('Failed to load team pricing')))
        return
      }
      setAuthQueryData<TeamAdminDetail>(
        client,
        teamAdminKeys.detail(saved.scope, saved.teamId),
        (current) =>
          current?.pricing.version === saved.expectedVersion
            ? {
                ...current,
                discount: saved.pricing.default_pay_ratio,
                pricing: saved.pricing,
              }
            : current
      )
      discardDraft(saved.teamId, saved.expectedVersion)
      void client.invalidateQueries({
        queryKey: teamAdminKeys.lists(saved.scope),
      })
      if (props.teamId === saved.teamId && props.scope === saved.scope) {
        toast.success(t('Saved'))
      }
    },
    onError: (error, input) => {
      handleServerError(error)
      if (getServerErrorStatus(error) === 409) {
        void client.invalidateQueries({
          queryKey: teamAdminKeys.detail(input.scope, input.teamId),
        })
      }
    },
  })

  return (
    <>
      <Sheet
        open={open && !verification.isActive}
        onOpenChange={(nextOpen) => {
          if (!nextOpen && verification.isActive) return
          props.onOpenChange(nextOpen)
        }}
      >
        <SheetContent
          keepMounted={verification.isActive}
          className={sideDrawerContentClassName('sm:max-w-3xl')}
        >
          <SheetHeader>
            <SheetTitle>
              {team ? `${team.name} #${team.id}` : t('Team details')}
            </SheetTitle>
            <SheetDescription>
              {t(
                'Members and team keys are managed by the team leader. This page is read-only except for team pricing.'
              )}
            </SheetDescription>
          </SheetHeader>
          <div className='flex min-h-0 flex-1 flex-col gap-5 overflow-y-auto px-4 pb-6'>
            {detail.isPending && open && <LoadingState />}
            {detail.isError && (
              <ErrorState onRetry={() => void detail.refetch()} />
            )}
            {team && (
              <>
                <TeamSummary team={team} />
                <TeamPricingEditor
                  key={team.id}
                  team={team}
                  draft={draft}
                  closing={props.closing}
                  readOnly={detail.isError}
                  isSaving={saving}
                  onDraftChange={(value) =>
                    setDraft({
                      ...(draft ?? createTeamPricingDraft(team.pricing)),
                      defaultRatio: value,
                    })
                  }
                  onDraftReset={() => {
                    if (draft) discardDraft(team.id, draft.expectedVersion)
                  }}
                  onGroupDraftChange={(id, value) => {
                    const current =
                      draft ?? createTeamPricingDraft(team.pricing)
                    setDraft({
                      ...current,
                      groupRatios: { ...current.groupRatios, [id]: value },
                    })
                  }}
                  onSave={(input) =>
                    savePricing.mutate({
                      scope: props.scope,
                      teamId: team.id,
                      siteId: team.site_id,
                      defaultPayRatio: input.defaultPayRatio,
                      groupPayRatios: input.groupPayRatios,
                      expectedVersion: team.pricing.version,
                    })
                  }
                />
                <Tabs defaultValue='members'>
                  <TabsList>
                    <TabsTrigger value='members'>
                      {t('Members')} ({team.members.length})
                    </TabsTrigger>
                    <TabsTrigger value='keys'>
                      {t('Team keys')} ({team.keys.length})
                    </TabsTrigger>
                    <TabsTrigger value='ledger'>
                      {t('Shared balance ledger')}
                    </TabsTrigger>
                  </TabsList>
                  <TabsContent value='members'>
                    <MembersTable team={team} />
                  </TabsContent>
                  <TabsContent value='keys'>
                    <KeysTable team={team} />
                  </TabsContent>
                  <TabsContent value='ledger'>
                    <LedgerTable
                      key={team.id}
                      scope={props.scope}
                      team={team}
                    />
                  </TabsContent>
                </Tabs>
              </>
            )}
          </div>
        </SheetContent>
      </Sheet>
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}

function TeamSummary(props: { team: TeamAdminDetail }) {
  const { t } = useTranslation()
  const { team } = props
  const items: Array<[string, ReactNode]> = [
    [t('Site'), team.site_id === 0 ? t('Main site') : team.site_name],
    [
      t('Leader'),
      formatUserIdentity(team.leader_user_id, team.leader_username),
    ],
    [
      t('Status'),
      <StatusBadge
        key='status'
        label={labelOf(t, TEAM_STATUS_LABELS, team.status)}
        variant={teamStatusVariant(team.status)}
      />,
    ],
    [t('Shared balance'), formatQuota(team.shared_quota)],
    [t('Active members'), String(team.active_members)],
    [t('Active keys'), String(team.active_keys)],
    [t('Created'), formatTimestampToDate(team.created_at)],
  ]
  if (team.closed_at > 0) {
    items.push([t('Closed at'), formatTimestampToDate(team.closed_at)])
  }
  if (team.source_site_id > 0) {
    items.push([
      t('Original site'),
      team.source_site_name || `#${team.source_site_id}`,
    ])
  }
  return (
    <dl className='grid grid-cols-1 gap-x-6 gap-y-2 text-sm sm:grid-cols-2'>
      {items.map(([label, value]) => (
        <div key={label} className='flex justify-between gap-3'>
          <dt className='text-muted-foreground'>{label}</dt>
          <dd className='text-right tabular-nums'>{value}</dd>
        </div>
      ))}
    </dl>
  )
}

type TeamPricingDraft = {
  teamId: number
  expectedVersion: number
  groupIds: string[]
  defaultRatio: string
  groupRatios: Record<string, string>
}

function createTeamPricingDraft(pricing: TeamPricing): TeamPricingDraft {
  return {
    teamId: pricing.team_id,
    expectedVersion: pricing.version,
    groupIds: pricing.pricing_groups.map((group) => group.id).sort(),
    defaultRatio: pricing.default_pay_ratio,
    groupRatios: { ...pricing.group_pay_ratios },
  }
}

// The group base can have more fractional digits than the editable rate.
// Keep the full product so a small positive quote never looks free.
function teamPricePreview(...factors: string[]): string | null {
  let product = 1n
  let scale = 0
  for (const factor of factors) {
    const value = factor.trim()
    if (!/^(?:\d+|\d*\.\d+)$/.test(value)) return null
    const [whole, fraction = ''] = value.split('.')
    product *= BigInt(whole + fraction)
    scale += fraction.length
  }
  if (scale === 0) return product.toString()
  const digits = product.toString().padStart(scale + 1, '0')
  const fraction = digits.slice(-scale).replace(/0+$/, '')
  const whole = digits.slice(0, -scale)
  return fraction ? `${whole}.${fraction}` : whole
}

function TeamPricingEditor(props: {
  team: TeamAdminDetail
  draft?: TeamPricingDraft
  closing?: boolean
  readOnly?: boolean
  isSaving: boolean
  onDraftChange: (value: string) => void
  onDraftReset: () => void
  onGroupDraftChange: (id: string, value: string) => void
  onSave: (input: {
    defaultPayRatio: string
    groupPayRatios: Record<string, string>
  }) => void
}) {
  const { t, i18n } = useTranslation()
  const { team } = props
  const pricing = team.pricing
  const isSubsite = pricing.site_id > 0
  const contentLanguage = toContentLang(i18n.resolvedLanguage || i18n.language)
  const groups = pricing.pricing_groups
    .map((group) => ({
      ...group,
      name:
        group.names[contentLanguage]?.trim() ||
        group.names.en?.trim() ||
        group.id,
    }))
    .sort((a, b) => compareGroupNames(a.name, b.name))
  const draft = props.draft ?? createTeamPricingDraft(pricing)
  const savedGroups = pricing.group_pay_ratios
  const currentGroupIds = groups.map((group) => group.id).sort()
  const isDraftStale =
    draft.expectedVersion !== pricing.version ||
    draft.groupIds.length !== currentGroupIds.length ||
    draft.groupIds.some((id, index) => id !== currentGroupIds[index])
  const trimmed = draft.defaultRatio.trim()
  const valid = validTeamDiscount(trimmed, isSubsite)
  const showError = trimmed !== '' && !valid
  const groupValidity = groups.every((group) => {
    const value = (draft.groupRatios[group.id] ?? '').trim()
    return value === '' || validTeamDiscount(value, isSubsite)
  })
  const hasChanges =
    trimmed !== pricing.default_pay_ratio ||
    groups.some(
      (group) =>
        (draft.groupRatios[group.id] ?? '').trim() !==
        (savedGroups[group.id] ?? '')
    )
  const siteActive = pricing.site_status === 'active'
  const canEditFields =
    team.status === 'active' && !props.closing && !props.readOnly && siteActive
  const editable = canEditFields && !isDraftStale
  const siteCostFactor = isSubsite ? pricing.cost_factor : '1'
  const supplyAvailable = Number(siteCostFactor) > 0
  const defaultPreview =
    valid && supplyAvailable
      ? teamPricePreview(
          '1',
          ...(isSubsite ? [siteCostFactor, trimmed] : [trimmed])
        )
      : null
  let defaultPreviewText = '—'
  if (defaultPreview !== null) {
    if (isSubsite) {
      defaultPreviewText = t(
        'Base {{base}} × supply {{supply}} × team {{team}} = {{effective}}x',
        {
          base: '1',
          supply: siteCostFactor,
          team: trimmed,
          effective: defaultPreview,
        }
      )
    } else {
      defaultPreviewText = t('Base {{base}} × team {{team}} = {{effective}}x', {
        base: '1',
        team: trimmed,
        effective: defaultPreview,
      })
    }
  }
  const saveInput = () => {
    const groupPayRatios: Record<string, string> = {}
    for (const group of groups) {
      const value = (draft.groupRatios[group.id] ?? '').trim()
      const previous = savedGroups[group.id] ?? ''
      if (value === previous) continue
      groupPayRatios[group.id] = value === '' ? '0' : value
    }
    props.onSave({ defaultPayRatio: trimmed, groupPayRatios })
  }
  return (
    <section className='flex flex-col gap-2'>
      <h3 className='text-sm font-medium'>
        {isSubsite
          ? t('Team supply price multipliers')
          : t('Team discount ratios')}
      </h3>
      <p className='text-muted-foreground text-sm tabular-nums'>
        {isSubsite
          ? t('Default supply price multiplier: {{value}}x', {
              value: pricing.default_pay_ratio,
            })
          : t('Default team discount ratio: {{value}}', {
              value: pricing.default_pay_ratio,
            })}
      </p>
      {isSubsite && !siteActive && (
        <Alert
          variant={
            pricing.site_status === 'closing' ? 'default' : 'destructive'
          }
        >
          <AlertDescription>
            {pricing.site_status === 'closing'
              ? t('Prices cannot be changed while the site is closing')
              : t('Site is not active')}
          </AlertDescription>
        </Alert>
      )}
      {isDraftStale && (
        <Alert variant='destructive'>
          <AlertDescription className='flex flex-wrap items-center justify-between gap-2'>
            <span>
              {t('Team pricing changed elsewhere. Reload before saving.')}
            </span>
            <Button
              type='button'
              variant='outline'
              disabled={props.isSaving}
              onClick={props.onDraftReset}
            >
              {t('Discard changes')}
            </Button>
          </AlertDescription>
        </Alert>
      )}
      {canEditFields && (
        <>
          <p className='text-muted-foreground text-sm'>
            {isSubsite
              ? t(
                  'Applied directly to the main-site supply price (1.0 to 10.0). Cannot be below the 1.0 supply floor. Shared balance is not changed.'
                )
              : t(
                  'Applied to the main-site group price (greater than 0, up to 1.0; for example, 0.8 means 80% of the main-site group price). Shared balance is not changed.'
                )}
          </p>
          <div className='flex flex-wrap items-end gap-2'>
            <div className='flex flex-col gap-1'>
              <Label htmlFor={`team-admin-discount-${team.id}`}>
                {isSubsite
                  ? t('Supply Price Multiplier')
                  : t('Team Discount Ratio')}
              </Label>
              <Input
                id={`team-admin-discount-${team.id}`}
                className='w-44'
                type='number'
                min={isSubsite ? SUBSITE_TEAM_MULTIPLIER_MIN : undefined}
                max={isSubsite ? TEAM_DISCOUNT_MAX : MAIN_TEAM_DISCOUNT_MAX}
                step='any'
                value={trimmed}
                disabled={!editable || props.isSaving}
                inputMode='decimal'
                autoComplete='off'
                aria-invalid={showError}
                placeholder={pricing.default_pay_ratio}
                onChange={(event) => props.onDraftChange(event.target.value)}
              />
            </div>
            <Button
              type='button'
              variant='outline'
              disabled={
                props.isSaving ||
                !valid ||
                !groupValidity ||
                !hasChanges ||
                isDraftStale
              }
              onClick={saveInput}
            >
              {t('Save')}
            </Button>
          </div>
          {showError ? (
            <p role='alert' className='text-destructive text-xs'>
              {isSubsite
                ? t(
                    'Supply price multiplier must be between 1.0 and 10.0 (up to 4 decimal places) and cannot be below the supply floor.'
                  )
                : t(
                    'Team discount ratio must be greater than 0 and at most 1.0 (up to 4 decimal places).'
                  )}
            </p>
          ) : null}
        </>
      )}
      <div className='mt-1 flex flex-col gap-2' aria-live='polite'>
        <p className='text-muted-foreground text-xs font-medium'>
          {t('Default multiplier preview at base group ratio 1.0')}
        </p>
        <p className='text-sm tabular-nums'>{defaultPreviewText}</p>
      </div>
      {groups.length > 0 ? (
        <div className='mt-2 flex flex-col gap-2'>
          <p className='text-muted-foreground text-xs'>
            {t('Billing-group overrides; leave blank to inherit the default.')}
          </p>
          <div className='grid gap-3 sm:grid-cols-2'>
            {groups.map((group) => {
              const id = group.id
              const value = draft.groupRatios[id] ?? ''
              const groupValid =
                value.trim() === '' ||
                validTeamDiscount(value.trim(), isSubsite)
              const effectiveTeamRatio = value.trim() || trimmed
              const effectiveGroupPrice =
                groupValid && valid && supplyAvailable
                  ? teamPricePreview(
                      group.base_ratio,
                      ...(isSubsite
                        ? [siteCostFactor, effectiveTeamRatio]
                        : [effectiveTeamRatio])
                    )
                  : null
              return (
                <div
                  key={id}
                  className='border-border flex flex-col gap-1 rounded-lg border p-3'
                >
                  <Label htmlFor={`team-admin-group-${team.id}-${id}`}>
                    {group.name}
                  </Label>
                  <p className='text-muted-foreground text-xs tabular-nums'>
                    {t('Base group multiplier: {{value}}x', {
                      value: group.base_ratio,
                    })}
                  </p>
                  <p className='text-muted-foreground text-xs tabular-nums'>
                    {value.trim()
                      ? t('Override {{value}}x', { value: value.trim() })
                      : t('Inherit default: {{value}}x', {
                          value: trimmed,
                        })}
                  </p>
                  <Input
                    id={`team-admin-group-${team.id}-${id}`}
                    type='number'
                    min={isSubsite ? SUBSITE_TEAM_MULTIPLIER_MIN : undefined}
                    max={isSubsite ? TEAM_DISCOUNT_MAX : MAIN_TEAM_DISCOUNT_MAX}
                    step='any'
                    inputMode='decimal'
                    autoComplete='off'
                    placeholder={draft.defaultRatio}
                    value={value}
                    aria-invalid={!groupValid}
                    disabled={!editable || props.isSaving}
                    onChange={(event) =>
                      props.onGroupDraftChange(id, event.target.value)
                    }
                  />
                  {!groupValid && (
                    <p role='alert' className='text-destructive text-xs'>
                      {isSubsite
                        ? t(
                            'Supply price multiplier must be between 1.0 and 10.0 (up to 4 decimal places).'
                          )
                        : t(
                            'Team discount ratio must be greater than 0 and at most 1.0 (up to 4 decimal places).'
                          )}
                    </p>
                  )}
                  <p className='text-muted-foreground text-xs tabular-nums'>
                    {t('Effective team multiplier: {{value}}x', {
                      value: effectiveGroupPrice ?? '—',
                    })}
                  </p>
                </div>
              )
            })}
          </div>
        </div>
      ) : (
        <EmptyState
          className='min-h-24'
          title={t('No active billing groups')}
        />
      )}
    </section>
  )
}

function MembersTable(props: { team: TeamAdminDetail }) {
  const { t } = useTranslation()
  if (props.team.members.length === 0) {
    return <EmptyState className='min-h-24' title={t('No data')} />
  }
  return (
    <Table aria-label={t('Members')}>
      <TableHeader>
        <TableRow>
          <TableHead>{t('ID / Username')}</TableHead>
          <TableHead>{t('Role')}</TableHead>
          <TableHead>{t('Account type')}</TableHead>
          <TableHead>{t('Status')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {props.team.members.map((member) => (
          <TableRow key={member.user_id}>
            <TableCell className='tabular-nums'>
              {formatUserIdentity(member.user_id, member.username)}
            </TableCell>
            <TableCell>
              {member.role === 'leader' ? t('Leader') : t('Member')}
            </TableCell>
            <TableCell>
              {member.independent_employee
                ? t('Team employee account')
                : t('Personal account')}
            </TableCell>
            <TableCell>
              {labelOf(t, MEMBER_STATUS_LABELS, member.status)}
            </TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}

function KeysTable(props: { team: TeamAdminDetail }) {
  const { t } = useTranslation()
  const names = new Map(
    props.team.members.map((member) => [member.user_id, member.username])
  )
  if (props.team.keys.length === 0) {
    return <EmptyState className='min-h-24' title={t('No team keys')} />
  }
  return (
    <Table aria-label={t('Team keys')}>
      <TableHeader>
        <TableRow>
          <TableHead>{t('Name')}</TableHead>
          <TableHead>{t('Token id')}</TableHead>
          <TableHead>{t('Member')}</TableHead>
          <TableHead>{t('Status')}</TableHead>
        </TableRow>
      </TableHeader>
      <TableBody>
        {props.team.keys.map((key) => (
          <TableRow key={key.token_id}>
            <TableCell>{key.name || '-'}</TableCell>
            <TableCell className='tabular-nums'>#{key.token_id}</TableCell>
            <TableCell className='tabular-nums'>
              {formatUserIdentity(
                key.user_id,
                key.username || names.get(key.user_id)
              )}
            </TableCell>
            <TableCell>{labelOf(t, KEY_STATUS_LABELS, key.status)}</TableCell>
          </TableRow>
        ))}
      </TableBody>
    </Table>
  )
}

function LedgerTable(props: { scope: TeamAdminScope; team: TeamAdminDetail }) {
  const { t } = useTranslation()
  const [page, setPage] = useState(1)
  const memberNames = new Map<number, string>([
    [props.team.leader_user_id, props.team.leader_username],
    ...props.team.members.map(
      (member) => [member.user_id, member.username] as const
    ),
  ])
  const ledger = useAuthQuery({
    queryKey: teamAdminKeys.ledger(props.scope, props.team.id, page),
    queryFn: () => listAdminTeamLedger(props.scope, props.team.id, page),
  })
  if (ledger.isPending) return <LoadingState />
  if (ledger.isError) {
    return <ErrorState onRetry={() => void ledger.refetch()} />
  }
  return (
    <div className='flex flex-col gap-2'>
      {ledger.data.items.length === 0 ? (
        <EmptyState className='min-h-24' title={t('No data')} />
      ) : (
        <Table aria-label={t('Shared balance ledger')}>
          <TableHeader>
            <TableRow>
              <TableHead>{t('Time')}</TableHead>
              <TableHead>{t('Type')}</TableHead>
              <TableHead className='text-right'>{t('Change')}</TableHead>
              <TableHead className='text-right'>{t('Balance after')}</TableHead>
              <TableHead>{t('Reference')}</TableHead>
              <TableHead>{t('Operator')}</TableHead>
            </TableRow>
          </TableHeader>
          <TableBody>
            {ledger.data.items.map((row) => (
              <TableRow key={row.id}>
                <TableCell className='whitespace-nowrap'>
                  {formatTimestamp(row.created_at)}
                </TableCell>
                <TableCell>
                  {labelOf(t, LEDGER_TYPE_LABELS, row.type)}
                </TableCell>
                <TableCell className='text-right tabular-nums'>
                  {row.delta_quota > 0 ? '+' : ''}
                  {formatQuota(row.delta_quota)}
                </TableCell>
                <TableCell className='text-right tabular-nums'>
                  {formatQuota(row.balance_after)}
                </TableCell>
                <TableCell className='max-w-56 truncate font-mono text-xs'>
                  {financialDisplayText(row.ref_id, '—')}
                </TableCell>
                <TableCell className='tabular-nums'>
                  {row.actor_user_id > 0
                    ? formatUserIdentity(
                        row.actor_user_id,
                        row.actor_username || memberNames.get(row.actor_user_id)
                      )
                    : '-'}
                </TableCell>
              </TableRow>
            ))}
          </TableBody>
        </Table>
      )}
      <PageSwitcher
        page={page}
        total={ledger.data.total}
        pageSize={TEAM_ADMIN_PAGE_SIZE}
        onPageChange={setPage}
      />
    </div>
  )
}
