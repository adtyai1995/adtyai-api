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
import { useAuthQuery } from '@/hooks/use-auth-query'
import { Lock } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { ErrorState } from '@/components/error-state'
import { LoadingState } from '@/components/loading-state'
import { RichContent } from '@/components/rich-content'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Card, CardContent } from '@/components/ui/card'
import { toContentLang, type ContentLang } from '@/lib/adty-lang'

async function loadOwnerManual(lang: ContentLang): Promise<string> {
  if (lang === 'zh-CN') {
    const mod = await import('../content/manual.zh-CN.md?raw')
    return mod.default
  }
  const mod = await import('../content/manual.en.md?raw')
  return mod.default
}

/** Authenticated internal operations manual visible only to site owners and Root. */
export function OwnerManualPanel() {
  const { t, i18n } = useTranslation()
  const lang = toContentLang(i18n.resolvedLanguage || i18n.language)
  const manual = useAuthQuery({
    queryKey: ['adty-owner-manual', lang],
    queryFn: () => loadOwnerManual(lang),
    staleTime: Number.POSITIVE_INFINITY,
  })

  return (
    <div className='flex flex-col gap-4'>
      <Alert>
        <Lock className='size-4' />
        <AlertDescription>
          {t(
            'Internal operations manual visible only to authenticated site owners and platform administrators.'
          )}
        </AlertDescription>
      </Alert>

      <Card>
        <CardContent className='pt-6'>
          {manual.isPending && <LoadingState />}
          {manual.isError && (
            <ErrorState onRetry={() => void manual.refetch()} />
          )}
          {manual.data && (
            <article className='mx-auto max-w-4xl'>
              <RichContent
                mode='markdown'
                content={manual.data}
                className='prose-neutral dark:prose-invert max-w-none [&_li]:leading-[1.8] [&_p]:leading-[1.8]'
              />
            </article>
          )}
        </CardContent>
      </Card>
    </div>
  )
}
