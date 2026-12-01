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
import { useQueryClient } from '@tanstack/react-query'
import { useEffect, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ErrorState } from '@/components/error-state'
import { ContentSection } from '@/components/layout'
import { SecureVerificationDialog } from '@/features/auth/secure-verification/components/secure-verification-dialog'
import { useSecureVerification } from '@/features/auth/secure-verification/hooks/use-secure-verification'
import { useAuthQuery } from '@/hooks/use-auth-query'
import { getServerErrorMessage } from '@/lib/server-error-message'

import {
  deleteGlossaryTermRequest,
  draftOfTranslationView,
  EMPTY_GLOSSARY_DRAFT,
  fetchTranslationConfig,
  fetchTranslationGlossary,
  fetchTranslationTasks,
  fetchTranslationUsage,
  formatTranslationRunOutput,
  isTranslationDraftReady,
  retryTranslationTaskRequest,
  runTranslationRequest,
  saveGlossaryTermRequest,
  saveManualTranslationRequest,
  saveTranslationConfig,
  testTranslationConnection,
  type GlossaryDraft,
  type LastTranslationTask,
  type TranslationDraft,
} from './api'
import { GlossarySection } from './glossary-section'
import { TranslationConfigSection } from './translation-config-section'
import { TranslationTasksSection } from './translation-tasks-section'

/**
 * Root configures the system translator. The form starts from the saved
 * configuration, so saving never resets fields the operator did not touch.
 * Saving and testing each need a fresh verification; customers are never
 * charged for translation.
 */
export function TranslationAdminPanel() {
  const { t } = useTranslation()
  const queryClient = useQueryClient()
  const verification = useSecureVerification()

  const config = useAuthQuery({
    queryKey: ['adty-translation', 'config'],
    queryFn: () => fetchTranslationConfig(t('Failed to load')),
  })
  const usage = useAuthQuery({
    queryKey: ['adty-translation', 'usage'],
    queryFn: () => fetchTranslationUsage(t('Failed to load')),
  })
  const tasksQuery = useAuthQuery({
    queryKey: ['adty-translation', 'tasks'],
    queryFn: () => fetchTranslationTasks(t('Failed to load')),
  })
  const glossaryQuery = useAuthQuery({
    queryKey: ['adty-translation', 'glossary'],
    queryFn: () => fetchTranslationGlossary(t('Failed to load')),
  })

  const [draft, setDraft] = useState<TranslationDraft>(() =>
    draftOfTranslationView(undefined)
  )
  const [draftDirty, setDraftDirty] = useState(false)
  const [objectKey, setObjectKey] = useState('')
  const [source, setSource] = useState('')
  const [result, setResult] = useState('')
  const [lastTask, setLastTask] = useState<LastTranslationTask | null>(null)
  const [editingTaskKey, setEditingTaskKey] = useState('')
  const [editingEnglish, setEditingEnglish] = useState('')
  const [glossaryDraft, setGlossaryDraft] =
    useState<GlossaryDraft>(EMPTY_GLOSSARY_DRAFT)
  const [error, setError] = useState('')
  const [pending, setPending] = useState(false)

  useEffect(() => {
    if (config.data && !draftDirty) {
      setDraft(draftOfTranslationView(config.data))
    }
  }, [config.data, draftDirty])

  const ready = isTranslationDraftReady(draft, config.data?.token_mask)
  const refreshConfig = () =>
    Promise.all([
      queryClient.invalidateQueries({
        queryKey: ['adty-translation', 'config'],
      }),
      queryClient.invalidateQueries({
        queryKey: ['adty-translation', 'usage'],
      }),
    ])
  const refreshTasks = () =>
    Promise.all([
      queryClient.invalidateQueries({
        queryKey: ['adty-translation', 'tasks'],
      }),
      queryClient.invalidateQueries({
        queryKey: ['adty-translation', 'usage'],
      }),
    ])
  const refreshGlossary = () =>
    queryClient.invalidateQueries({
      queryKey: ['adty-translation', 'glossary'],
    })

  const save = async () => {
    const proof = await verification.requestVerification({
      scope: 'adty.notice.configure',
      context: { action: 'translation.save', target: draft.mode },
      title: t('Confirm it is you'),
      description: t('Changing the translator requires a fresh verification.'),
    })
    if (!proof?.proof_token) return
    setPending(true)
    setError('')
    try {
      await saveTranslationConfig(draft, proof.proof_token, t('Failed to save'))
      setDraftDirty(false)
      toast.success(t('Saved successfully'))
      await refreshConfig()
    } catch (cause) {
      setError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      setPending(false)
    }
  }

  const test = async () => {
    const proof = await verification.requestVerification({
      scope: 'adty.notice.configure',
      context: { action: 'translation.test', target: 'translation' },
      title: t('Confirm it is you'),
      description: t('Testing the translator requires a fresh verification.'),
    })
    if (!proof?.proof_token) return
    setPending(true)
    setError('')
    try {
      await testTranslationConnection(
        proof.proof_token,
        t('Translator test failed')
      )
      toast.success(t('Translator test passed'))
      await refreshConfig()
    } catch (cause) {
      setError(getServerErrorMessage(cause, t('Translator test failed')))
    } finally {
      setPending(false)
    }
  }

  const translate = async () => {
    const targetKey =
      objectKey.trim() || lastTask?.object_key || 'notice:manual'
    if (!objectKey.trim()) {
      setObjectKey(targetKey)
    }
    setPending(true)
    setError('')
    try {
      const data = await runTranslationRequest(
        targetKey,
        source,
        t('Failed to save')
      )
      setLastTask({
        object_key: data?.object_key || targetKey,
        version: data?.version || 1,
        status: data?.status || (data?.english ? 'ready' : 'failed'),
      })
      setResult(formatTranslationRunOutput(data, source, t))
      await refreshTasks()
    } catch (cause) {
      setError(getServerErrorMessage(cause, t('Failed to save')))
    } finally {
      setPending(false)
    }
  }

  const retryTask = async (targetKey: string, version: number) => {
    setPending(true)
    setError('')
    try {
      const data = await retryTranslationTaskRequest(
        targetKey,
        version,
        t('Failed to save')
      )
      setLastTask({
        object_key: data.object_key || targetKey,
        version: data.version || version,
        status: data.status || (data.english ? 'ready' : 'failed'),
      })
      setResult(formatTranslationRunOutput(data, source, t))
      await refreshTasks()
    } catch (cause) {
      const message = getServerErrorMessage(cause, t('Failed to save'))
      setError(message)
      toast.error(message)
    } finally {
      setPending(false)
    }
  }

  const saveManualTranslation = async () => {
    if (!editingTaskKey || !editingEnglish.trim()) return
    setPending(true)
    setError('')
    try {
      await saveManualTranslationRequest(
        editingTaskKey,
        editingEnglish.trim(),
        t('Failed to save')
      )
      setEditingTaskKey('')
      setEditingEnglish('')
      toast.success(t('Saved successfully'))
      await refreshTasks()
    } catch (cause) {
      const message = getServerErrorMessage(cause, t('Failed to save'))
      setError(message)
      toast.error(message)
    } finally {
      setPending(false)
    }
  }

  const saveGlossaryTerm = async () => {
    if (!glossaryDraft.source.trim() || !glossaryDraft.target.trim()) return
    setPending(true)
    setError('')
    try {
      await saveGlossaryTermRequest(glossaryDraft, t('Failed to save'))
      setGlossaryDraft(EMPTY_GLOSSARY_DRAFT)
      toast.success(t('Saved successfully'))
      await refreshGlossary()
    } catch (cause) {
      const message = getServerErrorMessage(cause, t('Failed to save'))
      setError(message)
      toast.error(message)
    } finally {
      setPending(false)
    }
  }

  const deleteGlossaryTerm = async (id: number) => {
    setPending(true)
    setError('')
    try {
      await deleteGlossaryTermRequest(id, t('Failed to delete'))
      if (glossaryDraft.id === id) {
        setGlossaryDraft(EMPTY_GLOSSARY_DRAFT)
      }
      toast.success(t('Deleted successfully'))
      await refreshGlossary()
    } catch (cause) {
      const message = getServerErrorMessage(cause, t('Failed to delete'))
      setError(message)
      toast.error(message)
    } finally {
      setPending(false)
    }
  }

  const tasks = tasksQuery.data ?? []
  const glossaryTerms = glossaryQuery.data ?? []
  const showSections = !config.isPending && !config.isError

  return (
    <div className='flex min-w-0 flex-col gap-8'>
      <TranslationConfigSection
        configPending={config.isPending}
        configError={config.isError}
        configErrorObj={config.error}
        configData={config.data}
        usageData={usage.data}
        usageIsError={usage.isError}
        draft={draft}
        ready={ready}
        pending={pending}
        error={error}
        objectKey={objectKey}
        source={source}
        result={result}
        lastTask={lastTask}
        onRetryLoad={() => {
          void config.refetch()
          void usage.refetch()
          void tasksQuery.refetch()
          void glossaryQuery.refetch()
        }}
        onDraftPatch={(patch) => {
          setDraftDirty(true)
          setDraft((current) => ({ ...current, ...patch }))
        }}
        onSave={() => void save()}
        onTest={() => void test()}
        onObjectKeyChange={setObjectKey}
        onSourceChange={setSource}
        onTranslate={() => void translate()}
        onRetryTask={(key, version) => void retryTask(key, version)}
      />

      {showSections && tasksQuery.isError && (
        <ContentSection
          title={t('Translation tasks')}
          aria-label={t('Translation tasks')}
        >
          <ErrorState
            className='min-h-40'
            description={getServerErrorMessage(
              tasksQuery.error,
              t('Failed to load')
            )}
            onRetry={() => void tasksQuery.refetch()}
          />
        </ContentSection>
      )}

      {showSections && !tasksQuery.isError && tasks.length > 0 && (
        <TranslationTasksSection
          tasks={tasks}
          pending={pending}
          editingTaskKey={editingTaskKey}
          editingEnglish={editingEnglish}
          onRetryTask={(key, version) => void retryTask(key, version)}
          onSelectEditTask={(task) => {
            setEditingTaskKey(task.object_key)
            setEditingEnglish(task.english || '')
          }}
          onEditingEnglishChange={setEditingEnglish}
          onSaveManualTranslation={() => void saveManualTranslation()}
          onCancelEdit={() => {
            setEditingTaskKey('')
            setEditingEnglish('')
          }}
        />
      )}

      {showSections && glossaryQuery.isError && (
        <ContentSection title={t('Glossary')} aria-label={t('Glossary')}>
          <ErrorState
            className='min-h-40'
            description={getServerErrorMessage(
              glossaryQuery.error,
              t('Failed to load')
            )}
            onRetry={() => void glossaryQuery.refetch()}
          />
        </ContentSection>
      )}

      {showSections && !glossaryQuery.isError && (
        <GlossarySection
          terms={glossaryTerms}
          draft={glossaryDraft}
          pending={pending}
          onDraftChange={setGlossaryDraft}
          onSaveTerm={() => void saveGlossaryTerm()}
          onCancelEdit={() => setGlossaryDraft(EMPTY_GLOSSARY_DRAFT)}
          onDeleteTerm={(id) => void deleteGlossaryTerm(id)}
        />
      )}

      <SecureVerificationDialog {...verification.dialogProps} />
    </div>
  )
}
