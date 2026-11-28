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
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'

import { Alert, AlertDescription } from '@/components/ui/alert'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { api } from '@/lib/api'
import { formatQuota, formatTimestampToDate } from '@/lib/format'
import { createServerError } from '@/lib/server-error-message'

import type { TeamActionRunner, TeamMine } from './team-types'

type TeamOverviewSectionProps = {
  team: TeamMine
  isActive: boolean
}

/** Displays team metadata and read-only alert when the team is closed. */
export function TeamOverviewSection(props: TeamOverviewSectionProps) {
  const { t } = useTranslation()
  const team = props.team

  return (
    <>
      {!props.isActive && (
        <Alert>
          <AlertDescription>
            {t(
              'This team is closed. Members, keys and remaining balance are kept read-only for history.'
            )}
          </AlertDescription>
        </Alert>
      )}
      <dl className='grid grid-cols-2 gap-3 text-sm'>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground'>{t('Name')}</dt>
          <dd>{team.name}</dd>
        </div>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground'>{t('Status')}</dt>
          <dd>{props.isActive ? t('Active') : t('Closed')}</dd>
        </div>
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground'>{t('Shared quota')}</dt>
          <dd className='tabular-nums'>{formatQuota(team.shared_quota)}</dd>
        </div>
        {(team.site_id ?? 0) === 0 && Boolean(team.discount?.trim()) && (
          <div className='flex flex-col gap-1'>
            <dt className='text-muted-foreground'>
              {t('Post-discount payment ratio')}
            </dt>
            <dd className='tabular-nums'>{team.discount}</dd>
          </div>
        )}
        <div className='flex flex-col gap-1'>
          <dt className='text-muted-foreground'>{t('Role')}</dt>
          <dd>{team.role === 'leader' ? t('Leader') : t('Member')}</dd>
        </div>
        {!props.isActive && Boolean(team.closed_at) && (
          <div className='flex flex-col gap-1'>
            <dt className='text-muted-foreground'>{t('Closed at')}</dt>
            <dd className='tabular-nums'>
              {formatTimestampToDate(team.closed_at ?? 0)}
            </dd>
          </div>
        )}
      </dl>
    </>
  )
}

type TeamRenameFormProps = {
  team: TeamMine
  pending: boolean
  onRun: TeamActionRunner
}

/** Team leader rename input and submit action. */
export function TeamRenameForm(props: TeamRenameFormProps) {
  const { t } = useTranslation()
  const [rename, setRename] = useState(props.team.name)
  const nameTooLong = [...rename.trim()].length > 64

  useEffect(() => {
    setRename(props.team.name)
  }, [props.team.name])

  return (
    <>
      <div className='flex flex-col gap-1'>
        <Label htmlFor='team-rename'>{t('Team name')}</Label>
        <Input
          id='team-rename'
          aria-invalid={nameTooLong}
          aria-describedby={nameTooLong ? 'team-rename-error' : undefined}
          value={rename}
          onChange={(event) => setRename(event.target.value)}
        />
        {nameTooLong && (
          <p id='team-rename-error' role='alert'>
            {t('Team name must contain 1 to 64 characters')}
          </p>
        )}
      </div>
      <Button
        type='button'
        variant='outline'
        disabled={
          props.pending ||
          rename.trim() === '' ||
          rename.trim() === props.team.name ||
          nameTooLong
        }
        onClick={() =>
          void props.onRun(async () => {
            const response = await api.post(
              `/api/adty/teams/${props.team.team_id}/profile`,
              { name: rename.trim() }
            )
            if (!response.data?.success) {
              throw createServerError(response.data, t('Failed to save'))
            }
          })
        }
      >
        {t('Rename')}
      </Button>
    </>
  )
}
