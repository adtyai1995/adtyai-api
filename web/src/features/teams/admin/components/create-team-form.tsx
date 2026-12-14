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
import { useMutation, useQueryClient } from '@tanstack/react-query'
import { useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { PageSwitcher } from '@/components/data-table'
import { ErrorState } from '@/components/error-state'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { NativeSelect, NativeSelectOption } from '@/components/ui/native-select'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'
import { validTeamDiscount } from '@/features/teams/registration/discount'
import { searchUsers } from '@/features/users/api'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { api } from '@/lib/api'
import { formatUserIdentity } from '@/lib/format-user-identity'
import { handleServerError } from '@/lib/handle-server-error'
import { createIdempotencyKey } from '@/lib/idempotency'
import { requireServerSuccess } from '@/lib/server-error-message'
import type { OwnerCustomer, OwnerPage } from '@/lib/site-types'

import { teamAdminKeys, type TeamAdminScope } from '../api'

type LeaderCandidate = {
  id: number
  username: string
  status?: number
  adty_site_owner?: boolean
  is_site_owner?: boolean
}

function isActiveSiteOwner(user: LeaderCandidate): boolean {
  return Boolean(user.adty_site_owner || user.is_site_owner)
}

const DEFAULT_OWNER_PAGE_SIZE = 20

type CreateTeamPayload = {
  site_id?: number
  leader_id: number
  name: string
  discount: string
}

async function defaultLoadOwnerCustomers(
  page: number,
  pageSize: number
): Promise<OwnerPage<OwnerCustomer>> {
  const res = await api.get<{
    success: boolean
    message?: string
    data: OwnerPage<OwnerCustomer>
  }>('/api/adty/site/customers', {
    params: { p: page, page_size: pageSize },
  })
  return requireServerSuccess(res.data).data
}

async function defaultLookupOwnerCustomer(
  query: string
): Promise<OwnerCustomer> {
  const res = await api.get<{
    success: boolean
    message?: string
    data: OwnerCustomer
  }>('/api/adty/site/customers/lookup', {
    params: { q: query },
  })
  return requireServerSuccess(res.data).data
}

export type CreateTeamFormProps = {
  scope: TeamAdminScope
  siteId?: number
  closing?: boolean
  ownerPageSize?: number
  loadOwnerCustomers?: (page: number) => Promise<OwnerPage<OwnerCustomer>>
  lookupOwnerCustomer?: (query: string) => Promise<OwnerCustomer>
  onSubmitTeam?: (
    params: CreateTeamPayload,
    idempotencyKey: string
  ) => Promise<{ id: number; name: string }>
}

export function CreateTeamForm(props: CreateTeamFormProps) {
  const { t } = useTranslation()
  const client = useQueryClient()
  const verification = useSecureVerification()
  const isRoot = props.scope === 'root'
  const closing = Boolean(props.closing)
  const ownerPageSize = props.ownerPageSize ?? DEFAULT_OWNER_PAGE_SIZE
  const idPrefix = isRoot ? 'new-team' : 'owner-new-team'

  const [leader, setLeader] = useState('')
  const [name, setName] = useState('')
  const [discount, setDiscount] = useState('')
  const [search, setSearch] = useState('')
  const [lookupInput, setLookupInput] = useState('')
  const [lookedUp, setLookedUp] = useState<OwnerCustomer | null>(null)
  const [page, setPage] = useState(1)
  const attempt = useRef({ body: '', key: '' })

  const nameTooLong = [...name.trim()].length > 64
  const discountTrimmed = discount.trim()
  const discountInvalid =
    discountTrimmed !== '' && !validTeamDiscount(discountTrimmed, !isRoot)

  const candidates = useAuthQuery({
    queryKey: isRoot
      ? ['team-leader-candidates', 0, search, page]
      : ['owner-team-leader-candidates', page],
    queryFn: async (): Promise<{ items: LeaderCandidate[]; total: number }> => {
      if (isRoot) {
        const data = requireServerSuccess(
          await searchUsers({
            site_id: 0,
            keyword: search,
            role: '1',
            status: '1',
            p: page,
            page_size: 20,
          })
        ).data
        return {
          items: data?.items ?? [],
          total: data?.total ?? 0,
        }
      }
      const data = props.loadOwnerCustomers
        ? await props.loadOwnerCustomers(page)
        : await defaultLoadOwnerCustomers(page, ownerPageSize)
      return {
        items: data.items ?? [],
        total: data.total,
      }
    },
  })

  const lookup = useMutation({
    mutationFn: (q: string) =>
      props.lookupOwnerCustomer
        ? props.lookupOwnerCustomer(q)
        : defaultLookupOwnerCustomer(q),
    onSuccess: (customer) => {
      if (customer.status !== 1) {
        toast.error(
          t('This customer is disabled and cannot be set as team leader.')
        )
        return
      }
      setLookedUp(customer)
      setLeader(String(customer.id))
    },
    onError: (error) => handleServerError(error),
  })

  const create = useMutation({
    mutationFn: async () => {
      const params = isRoot
        ? {
            site_id: 0,
            leader_id: Number(leader),
            name: name.trim(),
            discount: discountTrimmed,
          }
        : {
            leader_id: Number(leader),
            name: name.trim(),
            discount: discountTrimmed,
          }
      const body = JSON.stringify(params)
      if (attempt.current.body !== body) {
        attempt.current = { body, key: createIdempotencyKey() }
      }
      if (props.onSubmitTeam) {
        return props.onSubmitTeam(params, attempt.current.key)
      }
      const proof = isRoot
        ? await verification.requestVerification({
            scope: 'adty.admin.pricing_policy',
            context: { action: 'team_create' },
            title: t('Confirm it is you'),
            description: t('Creating a team requires a fresh verification.'),
          })
        : await verification.requestVerification({
            scope: 'site.owner.manage',
            context: {
              action: 'team.manage',
              target: props.siteId ?? 0,
            },
            title: t('Confirm it is you'),
            description: t('Creating a team requires a fresh verification.'),
          })
      if (!proof?.proof_token) return null
      const endpoint = isRoot ? '/api/adty/admin/teams' : '/api/adty/site/teams'
      const { data } = await api.post<{
        success: boolean
        data: { Team: { id: number; name: string } }
      }>(endpoint, params, {
        headers: {
          'Idempotency-Key': attempt.current.key,
          'X-Security-Proof': proof.proof_token,
        },
      })
      return requireServerSuccess(data).data.Team
    },
    onSuccess: (created) => {
      if (!created) return
      setName('')
      setLeader('')
      setDiscount('')
      setLookedUp(null)
      setLookupInput('')
      attempt.current = { body: '', key: '' }
      void client.invalidateQueries({ queryKey: teamAdminKeys.all })
    },
    onError: (error) => handleServerError(error),
  })

  const pageItems = candidates.data?.items ?? []
  let options: LeaderCandidate[]
  if (isRoot) {
    options = pageItems.filter((user) => !isActiveSiteOwner(user))
  } else {
    const merged =
      lookedUp && !pageItems.some((item) => item.id === lookedUp.id)
        ? [lookedUp, ...pageItems]
        : pageItems
    options = merged.filter((user) => user.status === 1)
  }

  const sectionDescription = isRoot
    ? t('Teams created here belong to the main site.')
    : t('Teams created here belong to this subsite.')
  const discountLabel = isRoot
    ? t('Team Discount Ratio')
    : t('Supply Price Multiplier')
  const discountError = isRoot
    ? t(
        'Team discount ratio must be greater than 0 and at most 1.0 (up to 4 decimal places).'
      )
    : t(
        'Team supply price multiplier must be between 1.0 and 10.0 (up to 4 decimal places).'
      )
  const discountHint = isRoot
    ? t('Range (0, 1], up to 4 decimals. Leave blank for 1 (full price).')
    : t('Range [1, 10], up to 4 decimals. Leave blank for 1 (supply price).')

  return (
    <SettingsSection title={t('Create team')} description={sectionDescription}>
      <div className='flex max-w-2xl flex-col gap-5'>
        <div className='grid gap-4 sm:grid-cols-2'>
          {isRoot ? (
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor='new-team-leader-search'>
                {t('Search users')}
              </Label>
              <Input
                id='new-team-leader-search'
                className='max-w-sm'
                disabled={closing}
                value={search}
                onChange={(event) => {
                  setSearch(event.target.value)
                  setPage(1)
                  setLeader('')
                }}
              />
            </div>
          ) : (
            <div className='flex flex-col gap-1.5'>
              <Label htmlFor='owner-new-team-leader-lookup'>
                {t('Exact lookup (username or email)')}
              </Label>
              <div className='flex gap-2'>
                <Input
                  id='owner-new-team-leader-lookup'
                  className='max-w-sm'
                  disabled={closing || lookup.isPending}
                  value={lookupInput}
                  onChange={(event) => setLookupInput(event.target.value)}
                />
                <Button
                  type='button'
                  variant='outline'
                  disabled={closing || lookup.isPending || !lookupInput.trim()}
                  onClick={() => lookup.mutate(lookupInput.trim())}
                >
                  {t('Lookup')}
                </Button>
              </div>
            </div>
          )}
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor={`${idPrefix}-leader`}>{t('Leader')}</Label>
            <NativeSelect
              id={`${idPrefix}-leader`}
              className='w-full max-w-sm'
              disabled={closing}
              required
              value={leader}
              onChange={(event) => setLeader(event.target.value)}
            >
              <NativeSelectOption value=''>
                {t('Select user')}
              </NativeSelectOption>
              {options.map((user) => (
                <NativeSelectOption key={user.id} value={user.id}>
                  {formatUserIdentity(user.id, user.username)}
                </NativeSelectOption>
              ))}
            </NativeSelect>
            {candidates.isError && (
              <ErrorState onRetry={() => void candidates.refetch()} />
            )}
            <div className='pt-0.5'>
              <PageSwitcher
                page={page}
                pageSize={isRoot ? 20 : ownerPageSize}
                total={candidates.data?.total ?? 0}
                onPageChange={(next) => {
                  setLeader('')
                  setPage(next)
                }}
              />
            </div>
          </div>
        </div>
        <div className='grid gap-4 sm:grid-cols-2'>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor={`${idPrefix}-name`}>{t('Team name')}</Label>
            <Input
              id={`${idPrefix}-name`}
              className='max-w-sm'
              disabled={closing}
              aria-invalid={nameTooLong}
              aria-describedby={
                nameTooLong ? `${idPrefix}-name-error` : undefined
              }
              required
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
            {nameTooLong && (
              <p
                id={`${idPrefix}-name-error`}
                role='alert'
                className='text-destructive text-xs'
              >
                {t('Team name must contain 1 to 64 characters')}
              </p>
            )}
          </div>
          <div className='flex flex-col gap-1.5'>
            <Label htmlFor={`${idPrefix}-discount`}>{discountLabel}</Label>
            <Input
              id={`${idPrefix}-discount`}
              className='sm:max-w-44'
              inputMode='decimal'
              placeholder='1'
              disabled={closing}
              aria-invalid={discountInvalid}
              aria-describedby={
                discountInvalid
                  ? `${idPrefix}-discount-error`
                  : `${idPrefix}-discount-hint`
              }
              value={discount}
              onChange={(event) => setDiscount(event.target.value)}
            />
            {discountInvalid ? (
              <p
                id={`${idPrefix}-discount-error`}
                role='alert'
                className='text-destructive text-xs'
              >
                {discountError}
              </p>
            ) : (
              <p
                id={`${idPrefix}-discount-hint`}
                className='text-dim text-[12.5px] leading-relaxed'
              >
                {discountHint}
              </p>
            )}
          </div>
        </div>
        <div>
          <Button
            type='button'
            variant='brand'
            onClick={() => create.mutate()}
            disabled={
              closing ||
              create.isPending ||
              !leader ||
              !name.trim() ||
              nameTooLong ||
              discountInvalid
            }
          >
            {t('Create team')}
          </Button>
        </div>
        {create.data && (
          <p role='status' className='text-sm'>
            {t('Team created')} · {create.data.name} (#{create.data.id})
          </p>
        )}
      </div>
      <SecureVerificationDialog {...verification.dialogProps} />
    </SettingsSection>
  )
}
