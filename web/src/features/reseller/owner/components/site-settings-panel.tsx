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
import { useEffect, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { Button } from '@/components/ui/button'
import { Card, CardContent, CardHeader, CardTitle } from '@/components/ui/card'
import { Label } from '@/components/ui/label'
import { Switch } from '@/components/ui/switch'
import { Textarea } from '@/components/ui/textarea'
import { setAuthQueryData } from '@/hooks/use-auth-query'
import { useDraftNavigation } from '@/hooks/use-draft-navigation'
import { adtySiteQueryKey } from '@/lib/adty-site'
import { handleServerError } from '@/lib/handle-server-error'
import { STATUS_QUERY_KEY } from '@/lib/status-query'

import { requestSiteClose, saveOwnerSite, siteOwnerKeys } from '../api'
import type { OwnerSite } from '../types'
import { useOwnerVerification } from './owner-verification-context'
import { SiteLegalCard } from './site-legal-card'
import { SiteBrandCard } from './site-settings-brand-card'
import { SiteDomainsCard } from './site-settings-domains-card'

function SearchCard(props: { site: OwnerSite }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const closing = props.site.status === 'closing'
  const seo = useMutation({
    mutationFn: (value: boolean) => saveOwnerSite({ seo_index: value }),
    onSuccess: () =>
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all }),
    onError: (error) => handleServerError(error),
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Search engines')}</CardTitle>
      </CardHeader>
      <CardContent>
        <div className='flex items-center justify-between gap-4'>
          <Label htmlFor='seo-index'>
            {t('Let search engines index my site')}
          </Label>
          <Switch
            id='seo-index'
            checked={props.site.seo_index}
            disabled={closing || seo.isPending}
            onCheckedChange={(checked) => seo.mutate(checked)}
          />
        </div>
      </CardContent>
    </Card>
  )
}

function CloseRequestCard(props: { site: OwnerSite }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const owner = useOwnerVerification()
  const [reason, setReason] = useState('')
  useDraftNavigation(reason !== '')
  const requested =
    (props.site.close_requested_at ?? 0) > 0 || props.site.status === 'closing'
  const request = useMutation({
    mutationFn: async () => {
      const proof = await owner.verify('site.close', props.site.id)
      if (!proof) return null
      return requestSiteClose(reason.trim(), proof)
    },
    onSuccess: (res) => {
      if (!res) return
      toast.success(
        t(
          'Close request sent. When the site closes, customer balances and unredeemed redemption codes are automatically inherited by the main site.'
        )
      )
      setReason('')
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.site })
    },
    onError: (error) => handleServerError(error),
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Request to close this site')}</CardTitle>
      </CardHeader>
      <CardContent className='flex flex-col gap-3'>
        {requested ? (
          <p className='text-muted-foreground text-sm'>
            {t('Close requested')}
          </p>
        ) : (
          <div className='flex max-w-2xl flex-col gap-3'>
            <Label htmlFor='close-reason'>{t('Reason')}</Label>
            <Textarea
              id='close-reason'
              value={reason}
              onChange={(event) => setReason(event.target.value)}
            />
            <div>
              <Button
                type='button'
                variant='destructive'
                disabled={reason.trim() === '' || request.isPending}
                onClick={() => request.mutate()}
              >
                {t('Request to close this site')}
              </Button>
            </div>
          </div>
        )}
      </CardContent>
    </Card>
  )
}

function HomePageCard(props: { site: OwnerSite }) {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const saved = props.site.home_page_content ?? ''
  const [content, setContent] = useState(saved)
  const previousSaved = useRef(saved)
  useEffect(() => {
    if (previousSaved.current !== saved) {
      setContent((current) =>
        current === previousSaved.current ? saved : current
      )
      previousSaved.current = saved
    }
  }, [saved])
  const dirty = content !== saved
  useDraftNavigation(dirty)
  const closing = props.site.status === 'closing'
  const save = useMutation({
    mutationFn: () => saveOwnerSite({ home_page_content: content }),
    onSuccess: (updated) => {
      setAuthQueryData(queryClient, siteOwnerKeys.site, updated)
      const nextSaved = updated.home_page_content ?? ''
      previousSaved.current = nextSaved
      setContent(nextSaved)
      toast.success(t('Saved successfully'))
      void queryClient.invalidateQueries({ queryKey: siteOwnerKeys.all })
      void queryClient.invalidateQueries({ queryKey: adtySiteQueryKey })
      void queryClient.invalidateQueries({ queryKey: STATUS_QUERY_KEY })
    },
    onError: (error) => handleServerError(error),
  })
  return (
    <Card>
      <CardHeader>
        <CardTitle>{t('Custom Home Page')}</CardTitle>
      </CardHeader>
      <CardContent className='grid gap-3'>
        <p className='text-muted-foreground text-sm'>
          {t(
            'Enter Markdown, HTML, or an https:// URL (embedded as an iframe). Setting custom home page content replaces the default homepage and hides default status info.'
          )}
        </p>
        <div className='space-y-2'>
          <Label htmlFor='owner-home-page-content'>
            {t('Home page content')}
          </Label>
          <Textarea
            id='owner-home-page-content'
            rows={8}
            className='font-mono text-xs'
            disabled={closing || save.isPending}
            value={content}
            placeholder={t(
              'Leave empty to use the default homepage, or paste Markdown, HTML, or https://...'
            )}
            onChange={(event) => setContent(event.target.value)}
          />
        </div>
        <div className='flex flex-wrap gap-2'>
          <Button
            type='button'
            variant='brand'
            disabled={closing || !dirty || save.isPending}
            onClick={() => save.mutate()}
          >
            {t('Save home page')}
          </Button>
          {dirty && (
            <Button
              type='button'
              variant='outline'
              disabled={save.isPending}
              onClick={() => setContent(saved)}
            >
              {t('Reset')}
            </Button>
          )}
        </div>
      </CardContent>
    </Card>
  )
}

/** Site settings: brand, custom home page, legal docs, custom domains and SEO (task 11.6). */
export function SiteSettingsPanel(props: { site: OwnerSite }) {
  return (
    <div className='flex flex-col gap-6'>
      <SiteBrandCard site={props.site} />
      <HomePageCard site={props.site} />
      <SiteLegalCard site={props.site} />
      <SiteDomainsCard site={props.site} />
      <SearchCard site={props.site} />
      <CloseRequestCard site={props.site} />
    </div>
  )
}
