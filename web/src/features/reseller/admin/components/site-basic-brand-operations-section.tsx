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
import { useTranslation } from 'react-i18next'

import { MultiSelect } from '@/components/multi-select'
import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Input } from '@/components/ui/input'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { useGroupDisplay } from '@/hooks/use-group-display'

import type { SiteVisibilityDraft } from '../lib/site-visibility'
import { SiteVisibilityEditor } from './site-visibility-editor'

export function SiteHomeAndOperationsSections(props: {
  fieldId: string
  editable: boolean
  busy: boolean
  hasChanges: boolean
  dirty: boolean
  voucherUrlInvalid: boolean
  docsUrlInvalid: boolean
  visibilityValid: boolean
  homePageContent: string
  contactInfo: string
  allowedGroups: string
  seoIndex: boolean
  visibility: SiteVisibilityDraft
  reason: string
  onHomePageChange: (value: string) => void
  onContactChange: (value: string) => void
  onAllowedGroupsChange: (value: string) => void
  onSeoIndexChange: (value: boolean) => void
  onVisibilityChange: (value: SiteVisibilityDraft) => void
  onReasonChange: (value: string) => void
  onReset: () => void
}) {
  const { t } = useTranslation()
  const { fieldId, editable, busy } = props
  const display = useGroupDisplay()
  const selectedGroups = props.allowedGroups
    .split(',')
    .map((id) => id.trim())
    .filter(Boolean)
    .sort(display.compare)
  const groupIds = new Set([
    ...display.groups.filter((group) => group.visible).map((group) => group.id),
    ...selectedGroups,
  ])

  return (
    <>
      <SettingsSection
        title={t('Custom Home Page')}
        description={t(
          'Enter Markdown, HTML, or an http:// or https:// URL (embedded as an iframe). Setting custom home page content replaces the default homepage and hides default status info.'
        )}
      >
        <div className='space-y-2'>
          <Label htmlFor={`${fieldId}-home-page`}>
            {t('Home page content')}
          </Label>
          <Textarea
            id={`${fieldId}-home-page`}
            rows={6}
            className='font-mono text-xs'
            disabled={!editable || busy}
            value={props.homePageContent}
            placeholder={t(
              'Leave empty to use the default homepage, or paste Markdown, HTML, or https://...'
            )}
            onChange={(event) => props.onHomePageChange(event.target.value)}
          />
        </div>
      </SettingsSection>

      <SettingsSection
        title={t('Operations & Visibility')}
        description={t(
          'Manage owner contact, search engine indexing, allowed billing groups, and customer data visibility.'
        )}
      >
        <div className='grid max-w-3xl gap-5'>
          <div className='grid gap-4 sm:grid-cols-2'>
            <div className='space-y-1.5'>
              <Label htmlFor={`${fieldId}-contact`}>{t('Owner contact')}</Label>
              <Input
                id={`${fieldId}-contact`}
                disabled={!editable || busy}
                value={props.contactInfo}
                placeholder={t('Telegram, WeChat, or email for operations')}
                onChange={(event) => props.onContactChange(event.target.value)}
              />
            </div>

            <div className='space-y-1.5'>
              <Label htmlFor={`${fieldId}-allowed-groups`}>
                {t('Allowed groups')}
              </Label>
              <MultiSelect
                id={`${fieldId}-allowed-groups`}
                options={[...groupIds].map((id) => ({
                  value: id,
                  label: display.name(id),
                }))}
                selected={selectedGroups}
                placeholder={t('Every live billing group')}
                disabled={!editable || busy}
                onChange={(ids) => props.onAllowedGroupsChange(ids.join(', '))}
              />
              <p className='text-muted-foreground text-xs'>
                {t('Leave empty to allow every live billing group.')}
              </p>
            </div>
          </div>

          <div className='border-border flex items-center justify-between gap-4 border-t pt-4'>
            <div className='space-y-0.5'>
              <Label htmlFor={`${fieldId}-seo`}>
                {t('Let search engines index this site')}
              </Label>
              <p className='text-muted-foreground text-xs'>
                {t(
                  'Controls whether robots.txt and meta tags allow search engines to index the subsite.'
                )}
              </p>
            </div>
            <Switch
              id={`${fieldId}-seo`}
              checked={props.seoIndex}
              disabled={!editable || busy}
              onCheckedChange={props.onSeoIndexChange}
            />
          </div>

          <div className='border-border border-t pt-4'>
            <SiteVisibilityEditor
              value={props.visibility}
              onChange={props.onVisibilityChange}
              disabled={!editable || busy || !props.visibilityValid}
            />
            {!props.visibilityValid && (
              <p role='alert' className='text-destructive mt-2 text-sm'>
                {t(
                  'Saved site visibility settings are invalid. Reload or repair the saved settings before editing this site.'
                )}
              </p>
            )}
          </div>

          <div className='border-border space-y-1.5 border-t pt-4'>
            <Label htmlFor={`${fieldId}-reason`}>
              {t('Change note (optional)')}
            </Label>
            <Textarea
              id={`${fieldId}-reason`}
              rows={2}
              disabled={busy}
              value={props.reason}
              placeholder={t('Optional audit note for this update')}
              onChange={(event) => props.onReasonChange(event.target.value)}
            />
          </div>

          {editable && (
            <div className='flex flex-wrap items-center gap-2 pt-1'>
              <Button
                type='submit'
                variant='brand'
                disabled={
                  busy ||
                  !props.hasChanges ||
                  props.voucherUrlInvalid ||
                  props.docsUrlInvalid ||
                  !props.visibilityValid
                }
              >
                {t('Save site settings')}
              </Button>
              {props.dirty && (
                <Button
                  type='button'
                  variant='outline'
                  disabled={busy}
                  onClick={props.onReset}
                >
                  {t('Reset')}
                </Button>
              )}
            </div>
          )}
        </div>
      </SettingsSection>
    </>
  )
}
