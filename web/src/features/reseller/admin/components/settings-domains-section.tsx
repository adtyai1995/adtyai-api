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
import { Plus, Trash2 } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { SettingsSection } from '@/components/settings/settings-section'
import { Button } from '@/components/ui/button'
import { Checkbox } from '@/components/ui/checkbox'
import { Label } from '@/components/ui/label'
import { Textarea } from '@/components/ui/textarea'

import { newRowKey, type ResellerDrafts } from '../lib/settings'
import type { ResellerSettings } from '../types'
import { EdgeStatusCard } from './edge-status-card'
import { SecretField, SwitchRow, TextField } from './setting-fields'

export function SettingsDomainsSection(props: {
  saved: ResellerSettings
  drafts: ResellerDrafts
  disabled: boolean
  secretsDisabled: boolean
  rootsSet: boolean
  cfReady: boolean
  edgeReady: boolean
  canManageEdge: boolean
  checkingProvider: boolean
  onCheckProvider: (provider: 'cloudflare' | 'aliyun') => void
  onSet: <K extends keyof ResellerDrafts>(
    key: K,
    value: ResellerDrafts[K]
  ) => void
}) {
  const { t } = useTranslation()
  const { saved, drafts, disabled, secretsDisabled, onSet } = props

  return (
    <>
      <SettingsSection title={t('Domains')}>
        <fieldset className='grid max-w-3xl gap-4 sm:grid-cols-2'>
          <legend className='sr-only'>{t('Domains')}</legend>
          <div className='space-y-2'>
            <Label htmlFor='reseller-roots'>
              {t('Root domains (one per line)')}
            </Label>
            <Textarea
              id='reseller-roots'
              rows={3}
              value={drafts.root_domains}
              disabled={disabled}
              onChange={(event) => onSet('root_domains', event.target.value)}
            />
            {!props.rootsSet && (
              <p className='text-warning text-xs'>{t('Not configured')}</p>
            )}
          </div>
          <div className='space-y-2'>
            <Label htmlFor='reseller-reserved'>
              {t('Reserved subdomains (one per line)')}
            </Label>
            <Textarea
              id='reseller-reserved'
              rows={3}
              value={drafts.reserved_subdomains}
              disabled={disabled}
              onChange={(event) =>
                onSet('reserved_subdomains', event.target.value)
              }
            />
          </div>
          <div className='sm:col-span-2'>
            <p className='text-dim text-[13px]'>
              {t('Unknown host')} · {t('Return 404')}
            </p>
          </div>
        </fieldset>
      </SettingsSection>

      <SettingsSection title={t('Custom domains (Cloudflare for SaaS)')}>
        <fieldset className='grid max-w-3xl gap-4 sm:grid-cols-2'>
          <legend className='sr-only'>
            {t('Custom domains (Cloudflare for SaaS)')}
          </legend>
          <div className='flex flex-wrap gap-2 sm:col-span-2'>
            <Button
              type='button'
              variant='outline'
              disabled={secretsDisabled || props.checkingProvider}
              onClick={() => props.onCheckProvider('cloudflare')}
            >
              {t('Check Cloudflare')}
            </Button>
            <Button
              type='button'
              variant='outline'
              disabled={secretsDisabled || props.checkingProvider}
              onClick={() => props.onCheckProvider('aliyun')}
            >
              {t('Check AliDNS')}
            </Button>
          </div>
          <SwitchRow
            label={t('Automate platform domains')}
            checked={drafts.domain_automation_enabled}
            disabled={secretsDisabled}
            onCheckedChange={(value) =>
              onSet('domain_automation_enabled', value)
            }
          />
          <TextField
            label={t('AliDNS managed root domain')}
            value={drafts.aliyun_domain}
            disabled={secretsDisabled}
            onChange={(value) => onSet('aliyun_domain', value)}
          />
          <TextField
            label={t('Mainland CNAME target')}
            value={drafts.domain_mainland_target}
            disabled={secretsDisabled}
            onChange={(value) => onSet('domain_mainland_target', value)}
          />
          <SecretField
            label={t('AliDNS AccessKey ID')}
            value={drafts.aliyun_id}
            configured={!!saved.aliyun_id_configured && !drafts.clear_aliyun}
            disabled={secretsDisabled}
            onChange={(value) => onSet('aliyun_id', value)}
          />
          <SecretField
            label={t('AliDNS AccessKey Secret')}
            value={drafts.aliyun_secret}
            configured={
              !!saved.aliyun_secret_configured && !drafts.clear_aliyun
            }
            disabled={secretsDisabled}
            onChange={(value) => onSet('aliyun_secret', value)}
          />
          <SwitchRow
            label={t('Remove saved AliDNS credentials')}
            checked={drafts.clear_aliyun}
            disabled={secretsDisabled}
            onCheckedChange={(value) => onSet('clear_aliyun', value)}
          />
          <SecretField
            label={t('Cloudflare API token')}
            value={drafts.cloudflare_token}
            configured={
              saved.cloudflare_token_configured &&
              !drafts.clear_cloudflare_token
            }
            disabled={secretsDisabled}
            onChange={(value) => onSet('cloudflare_token', value)}
          />
          <TextField
            label={t('Cloudflare zone ID')}
            required
            value={drafts.cloudflare_zone_id}
            disabled={secretsDisabled}
            onChange={(value) => onSet('cloudflare_zone_id', value)}
          />
          <TextField
            label={t('Cloudflare account ID')}
            required
            value={drafts.cloudflare_account_id}
            disabled={secretsDisabled}
            onChange={(value) => onSet('cloudflare_account_id', value)}
          />
          <TextField
            label={t('CNAME target')}
            required
            placeholder='customers.example.com'
            value={drafts.cname_target}
            disabled={secretsDisabled}
            onChange={(value) => onSet('cname_target', value)}
          />
          <TextField
            label={t('Fallback origin')}
            required
            value={drafts.fallback_origin}
            disabled={secretsDisabled}
            onChange={(value) => onSet('fallback_origin', value)}
          />
          {saved.cloudflare_token_configured && (
            <div className='flex h-8 items-center gap-2 self-end'>
              <Checkbox
                id='reseller-clear-token'
                checked={drafts.clear_cloudflare_token}
                disabled={secretsDisabled}
                onCheckedChange={(value) =>
                  onSet('clear_cloudflare_token', value === true)
                }
              />
              <Label htmlFor='reseller-clear-token'>
                {t('Remove the saved token')}
              </Label>
            </div>
          )}
          <div className='border-border space-y-2 border-t pt-4 sm:col-span-2'>
            <Label>{t('Turnstile widgets')}</Label>
            <p className='text-dim text-[12.5px] leading-relaxed'>
              {t(
                'Optional Cloudflare Turnstile captcha pool for custom or automated site domains (up to 10 domains per widget). Leave empty if not using custom domain captcha yet.'
              )}
            </p>
            {drafts.widgets.map((widget, index) => (
              <div
                key={widget.key}
                className='grid items-end gap-2 sm:grid-cols-[1fr_1fr_1fr_auto]'
              >
                <TextField
                  label={t('Widget ID of widget {{n}}', { n: index + 1 })}
                  value={widget.id}
                  disabled={secretsDisabled}
                  onChange={(value) =>
                    onSet(
                      'widgets',
                      drafts.widgets.map((item, i) =>
                        i === index ? { ...item, id: value } : item
                      )
                    )
                  }
                />
                <TextField
                  label={t('Site key of widget {{n}}', { n: index + 1 })}
                  value={widget.site_key}
                  disabled={secretsDisabled}
                  onChange={(value) =>
                    onSet(
                      'widgets',
                      drafts.widgets.map((item, i) =>
                        i === index ? { ...item, site_key: value } : item
                      )
                    )
                  }
                />
                <SecretField
                  label={t('Secret of widget {{n}}', { n: index + 1 })}
                  value={widget.secret}
                  configured={
                    saved.turnstile_secret_configured?.[widget.id] === true
                  }
                  disabled={secretsDisabled}
                  onChange={(value) =>
                    onSet(
                      'widgets',
                      drafts.widgets.map((item, i) =>
                        i === index ? { ...item, secret: value } : item
                      )
                    )
                  }
                />
                <Button
                  type='button'
                  variant='ghost'
                  size='icon'
                  disabled={secretsDisabled}
                  aria-label={t('Remove widget {{n}}', { n: index + 1 })}
                  onClick={() =>
                    onSet(
                      'widgets',
                      drafts.widgets.filter((_, i) => i !== index)
                    )
                  }
                >
                  <Trash2 aria-hidden />
                </Button>
              </div>
            ))}
            <Button
              type='button'
              variant='outline'
              size='sm'
              disabled={secretsDisabled}
              onClick={() =>
                onSet('widgets', [
                  ...drafts.widgets,
                  { key: newRowKey(), id: '', site_key: '', secret: '' },
                ])
              }
            >
              <Plus aria-hidden />
              {t('Add widget')}
            </Button>
            {drafts.widgets.length === 0 &&
              (drafts.custom_domain_enabled ||
                drafts.domain_automation_enabled) && (
                <p className='text-warning text-xs'>{t('Not configured')}</p>
              )}
          </div>
        </fieldset>
      </SettingsSection>

      <SettingsSection title={t('Mainland China acceleration (Edge CDN)')}>
        <fieldset className='grid max-w-3xl gap-4 sm:grid-cols-2'>
          <legend className='sr-only'>
            {t('Mainland China acceleration (Edge CDN)')}
          </legend>
          <div className='sm:col-span-2'>
            <SwitchRow
              label={t('Enable mainland China acceleration')}
              checked={drafts.edge_mainland_enabled}
              disabled={
                secretsDisabled ||
                (!props.edgeReady && !drafts.edge_mainland_enabled)
              }
              hint={
                props.edgeReady
                  ? undefined
                  : t(
                      'Configure Cloudflare, the mainland CNAME target, and the ACME verification alias suffix first.'
                    )
              }
              onCheckedChange={(value) => onSet('edge_mainland_enabled', value)}
            />
          </div>
          <TextField
            label={t('ACME verification alias suffix')}
            placeholder='acme.adtyaicf.top'
            value={drafts.edge_acme_alias_suffix}
            disabled={secretsDisabled}
            onChange={(value) => onSet('edge_acme_alias_suffix', value)}
          />
          <TextField
            label={t('ACME registration email')}
            placeholder='ops@example.com'
            value={drafts.edge_acme_email}
            disabled={secretsDisabled}
            onChange={(value) => onSet('edge_acme_email', value)}
          />
          <div className='space-y-2 sm:col-span-2'>
            <Label htmlFor='reseller-edge-node-ips'>
              {t('Edge node IPv4 addresses (one per line)')}
            </Label>
            <Textarea
              id='reseller-edge-node-ips'
              rows={3}
              className='font-mono text-sm'
              placeholder={'203.0.113.10\n203.0.113.11'}
              value={drafts.edge_node_ips}
              disabled={secretsDisabled}
              onChange={(event) => onSet('edge_node_ips', event.target.value)}
            />
            <p className='text-muted-foreground text-xs'>
              {t(
                'Enter one or more Hong Kong edge VPS public IPv4 addresses (one per line or comma-separated). One IP runs as a single node; multiple IPs enable DNS round-robin.'
              )}
            </p>
          </div>
          <SwitchRow
            label={t("Use Let's Encrypt staging environment")}
            checked={drafts.edge_acme_staging}
            disabled={secretsDisabled}
            hint={t(
              'Staging certificates are not trusted by browsers. Use staging only during initial DNS and sync verification.'
            )}
            onCheckedChange={(value) => onSet('edge_acme_staging', value)}
          />
          <SwitchRow
            label={t('Enable origin HTTPS health probe')}
            checked={drafts.edge_probe_enabled}
            disabled={secretsDisabled}
            hint={t(
              'Periodically probe every configured edge node over HTTPS from the origin server every minute.'
            )}
            onCheckedChange={(value) => {
              onSet('edge_probe_enabled', value)
              if (!value && drafts.edge_auto_failover) {
                onSet('edge_auto_failover', false)
              }
            }}
          />
          <div className='sm:col-span-2'>
            <SwitchRow
              label={t('Automatic node failover')}
              checked={drafts.edge_auto_failover}
              disabled={
                secretsDisabled ||
                (!drafts.edge_probe_enabled && !drafts.edge_auto_failover)
              }
              hint={
                drafts.edge_probe_enabled
                  ? t(
                      'Automatically remove a node from DNS after 3 consecutive probe failures, restore it after 2 consecutive successes, and fail over to Cloudflare if all nodes fail.'
                    )
                  : t('Enable origin HTTPS health probe first.')
              }
              onCheckedChange={(value) => onSet('edge_auto_failover', value)}
            />
          </div>
          <div className='border-border grid gap-4 border-t pt-4 sm:col-span-2 sm:grid-cols-2'>
            <div className='sm:col-span-2'>
              <SwitchRow
                label={t('Accelerate main site website domain')}
                checked={drafts.edge_main_site_enabled}
                disabled={
                  secretsDisabled ||
                  (!drafts.edge_main_site_host.trim() &&
                    !drafts.edge_main_site_enabled)
                }
                hint={
                  drafts.edge_main_site_host.trim()
                    ? t(
                        'Issue a dedicated edge certificate for the main site website domain and include it in the edge node manifest (leave origin SNI blank to reuse fallback origin).'
                      )
                    : t(
                        'Enter the main site website hostname first (for example www.adtyai.com). Keep the apex domain on Cloudflare 301 redirect and never put an API domain here.'
                      )
                }
                onCheckedChange={(value) =>
                  onSet('edge_main_site_enabled', value)
                }
              />
            </div>
            <TextField
              label={t('Main site edge hostname')}
              placeholder='www.adtyai.com'
              value={drafts.edge_main_site_host}
              disabled={secretsDisabled}
              onChange={(value) => onSet('edge_main_site_host', value)}
            />
            <TextField
              label={t('Main site origin SNI (optional)')}
              placeholder='www.adtyai.com'
              value={drafts.edge_main_site_origin_sni}
              disabled={secretsDisabled}
              onChange={(value) => onSet('edge_main_site_origin_sni', value)}
            />
          </div>
          <EdgeStatusCard canManage={props.canManageEdge} />
        </fieldset>
      </SettingsSection>

      <SettingsSection title={t('Features')}>
        <fieldset className='flex max-w-xl flex-col gap-3'>
          <legend className='sr-only'>{t('Features')}</legend>
          <SwitchRow
            label={t('Custom domains')}
            checked={drafts.custom_domain_enabled}
            disabled={
              disabled || (!props.cfReady && !drafts.custom_domain_enabled)
            }
            hint={
              props.cfReady
                ? undefined
                : t(
                    'Fill in the Cloudflare API token, zone ID and CNAME target first.'
                  )
            }
            onCheckedChange={(value) => onSet('custom_domain_enabled', value)}
          />
        </fieldset>
      </SettingsSection>
    </>
  )
}
