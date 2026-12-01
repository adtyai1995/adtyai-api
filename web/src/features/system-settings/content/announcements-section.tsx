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

import { SettingsSwitchField } from '@/components/settings/settings-form-layout'
import { SettingsSection } from '@/components/settings/settings-section'
import { NotificationManager } from '@/features/notifications/announcements/components/notification-manager'

import { useUpdateOption } from '../hooks/use-update-option'

type AnnouncementsSectionProps = {
  enabled: boolean
}

export function AnnouncementsSection({ enabled }: AnnouncementsSectionProps) {
  const { t } = useTranslation()
  const updateOption = useUpdateOption()
  const [isEnabled, setIsEnabled] = useState(enabled)

  useEffect(() => {
    setIsEnabled(enabled)
  }, [enabled])

  const handleToggleEnabled = async (checked: boolean) => {
    if (updateOption.isPending) return
    try {
      await updateOption.mutateAsync({
        key: 'console_setting.announcements_enabled',
        value: checked,
      })
      setIsEnabled(checked)
    } catch {
      // Handled by useUpdateOption onError.
    }
  }

  return (
    <div className='flex min-w-0 flex-col gap-8'>
      <SettingsSection title={t('Announcements')}>
        <SettingsSwitchField
          checked={isEnabled}
          onCheckedChange={handleToggleEnabled}
          disabled={updateOption.isPending}
          label={t('Enabled')}
          description={t(
            'When disabled, published announcements are hidden from the public dashboard.'
          )}
          className='py-0'
        />
      </SettingsSection>
      <NotificationManager mode='root' />
    </div>
  )
}
