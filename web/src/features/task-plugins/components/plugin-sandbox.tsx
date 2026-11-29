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
import { Play } from 'lucide-react'
import { useTranslation } from 'react-i18next'

import { CodeBlock, CodeBlockEditor } from '@/components/ai-elements/code-block'
import { Button } from '@/components/ui/button'
import { Combobox } from '@/components/ui/combobox'
import {
  SecureVerificationDialog,
  useSecureVerification,
} from '@/features/auth/secure-verification'

import {
  usePluginDryRun,
  type PluginDryRunState,
} from '../hooks/use-plugin-dry-run'

const hooks = [
  'resolveRequest',
  'buildSubmitRequest',
  'parseSubmitResponse',
  'extractUsage',
  'extractUsageOnSubmit',
  'extractUsageOnComplete',
  'buildQueryRequest',
  'parseTaskResult',
  'buildBatchQueryRequest',
  'parseBatchResult',
  'buildContentRequest',
  'renderers.openai_video',
]

function PluginSandboxView(props: { state: PluginDryRunState }) {
  const { t } = useTranslation()
  const { state } = props
  return (
    <div className='flex flex-col gap-4'>
      <Combobox
        options={hooks.map((item) => ({ value: item, label: item }))}
        value={state.hook}
        onValueChange={(value) => state.setHook(value ?? '')}
        aria-label={t('Hook')}
      />
      <CodeBlockEditor
        ariaLabel={t('Arguments JSON')}
        language='json'
        onChange={state.setArgs}
        rows={12}
        title={t('Arguments JSON')}
        value={state.args}
      />
      <Button disabled={state.isPending} onClick={state.run}>
        <Play aria-hidden='true' />
        {state.isPending ? t('Running dry run') : t('Run dry run')}
      </Button>
      {state.output && (
        <CodeBlock
          code={state.output}
          language='json'
          title={t('Dry run result')}
        />
      )}
    </div>
  )
}

function StandalonePluginSandbox(props: { pluginKey: string }) {
  const verification = useSecureVerification()
  const state = usePluginDryRun(
    props.pluginKey,
    verification.requestVerification
  )
  return (
    <>
      <PluginSandboxView state={state} />
      <SecureVerificationDialog {...verification.dialogProps} />
    </>
  )
}

export function PluginSandbox(props: {
  pluginKey: string
  state?: PluginDryRunState
}) {
  if (props.state) {
    return <PluginSandboxView state={props.state} />
  }
  return <StandalonePluginSandbox pluginKey={props.pluginKey} />
}
