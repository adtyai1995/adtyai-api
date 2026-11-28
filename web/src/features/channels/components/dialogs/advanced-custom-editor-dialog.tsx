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
  Check,
  ChevronDown,
  ChevronRight,
  CircleDollarSign,
  Code2,
  ListTree,
} from 'lucide-react'
import { useEffect, useMemo, useRef, useState } from 'react'
import { useTranslation } from 'react-i18next'
import { toast } from 'sonner'

import { ConfirmDialog } from '@/components/confirm-dialog'
import { Dialog } from '@/components/dialog'
import { JsonCodeEditor } from '@/components/json-code-editor'
import { Alert, AlertDescription } from '@/components/ui/alert'
import { Badge } from '@/components/ui/badge'
import { Button } from '@/components/ui/button'
import {
  Collapsible,
  CollapsibleContent,
  CollapsibleTrigger,
} from '@/components/ui/collapsible'
import { Combobox } from '@/components/ui/combobox'
import {
  Select,
  SelectContent,
  SelectGroup,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from '@/components/ui/select'
import { Tabs, TabsContent, TabsList, TabsTrigger } from '@/components/ui/tabs'

import {
  ADVANCED_CUSTOM_BALANCE_LABEL,
  ADVANCED_CUSTOM_BALANCE_PATH,
  ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS,
  ADVANCED_CUSTOM_MODEL_LIST_LABEL,
  ADVANCED_CUSTOM_MODEL_LIST_PATH,
  ADVANCED_CUSTOM_TEMPLATE_OPTIONS,
  createAdvancedCustomConfig,
  createAdvancedCustomRoute,
  getAdvancedCustomIncomingPathLabel,
  getAdvancedCustomManagementRoute,
  getAdvancedCustomTemplateConfig,
  isAdvancedCustomManagementPath,
  normalizeAdvancedCustomConfig,
  parseAdvancedCustomConfig,
  replaceAdvancedCustomForwardingRoutes,
  replaceAdvancedCustomManagementRoute,
  stringifyAdvancedCustomConfig,
  validateAdvancedCustomConfig,
} from '../../lib/advanced-custom'
import type { AdvancedCustomConfig, AdvancedCustomRoute } from '../../types'
import {
  buildRouteGroups,
  fixCatchAllOrderRoutes,
  getRouteIncomingPath,
  moveRouteToGroupEndRoutes,
  moveRouteWithinGroupRoutes,
  updateGroupIncomingPathRoutes,
  type AdvancedCustomRouteGroup,
} from './advanced-custom-route-actions'
import { RouteModeBadges } from './advanced-custom-route-editor'
import {
  ManagementRouteEditor,
  RouteGroupEditor,
} from './advanced-custom-route-group-editor'

type AdvancedCustomEditorDialogProps = {
  open: boolean
  value: string
  onOpenChange: (open: boolean) => void
  onSave: (value: string) => void
}

type AdvancedCustomEditorTab = 'forwarding' | 'models' | 'balance' | 'json'

const catchAllOrderErrorMessage =
  'Catch-all route must be last for the same incoming path'
const emptyAdvancedRoutes: AdvancedCustomRoute[] = []
const advancedCustomTabs = new Set<AdvancedCustomEditorTab>([
  'forwarding',
  'models',
  'balance',
  'json',
])

export function AdvancedCustomEditorDialog({
  open,
  value,
  onOpenChange,
  onSave,
}: AdvancedCustomEditorDialogProps) {
  const { t } = useTranslation()
  const routeKeyCounterRef = useRef(0)
  const [config, setConfig] = useState<AdvancedCustomConfig>(
    () => parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
  )
  const [routeKeys, setRouteKeys] = useState<string[]>(() => {
    const initialConfig =
      parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
    const normalized = normalizeAdvancedCustomConfig(initialConfig)
    return (normalized.advanced_routes || []).map(
      (_, routeIndex) => `advanced-custom-route-initial-${routeIndex}`
    )
  })
  const [activeTab, setActiveTab] =
    useState<AdvancedCustomEditorTab>('forwarding')
  const [jsonText, setJsonText] = useState(() =>
    stringifyAdvancedCustomConfig(
      parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
    )
  )
  const [jsonError, setJsonError] = useState('')
  const [templateKey, setTemplateKey] = useState(
    ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0]?.value || ''
  )
  const [templateConfirmOpen, setTemplateConfirmOpen] = useState(false)
  const [expandedRouteGroups, setExpandedRouteGroups] = useState<Set<string>>(
    () => new Set()
  )

  const normalizedConfig = useMemo(
    () => normalizeAdvancedCustomConfig(config),
    [config]
  )
  const routes = normalizedConfig.advanced_routes || emptyAdvancedRoutes
  const allRouteRows = useMemo(
    () =>
      routes.map((route, index) => ({
        route,
        index,
        routeKey:
          routeKeys.at(index) ||
          route.incoming_path ||
          route.upstream_path ||
          route.converter ||
          'advanced-custom-route',
      })),
    [routeKeys, routes]
  )
  const routeRows = useMemo(
    () =>
      allRouteRows.filter(
        (routeRow) =>
          !isAdvancedCustomManagementPath(getRouteIncomingPath(routeRow.route))
      ),
    [allRouteRows]
  )
  const routeGroups = useMemo(() => buildRouteGroups(routeRows), [routeRows])
  const usedIncomingPaths = useMemo(
    () => new Set(routeGroups.map((routeGroup) => routeGroup.incomingPath)),
    [routeGroups]
  )
  const availableIncomingPathOptions = useMemo(
    () =>
      ADVANCED_CUSTOM_INCOMING_PATH_OPTIONS.filter(
        (option) =>
          !isAdvancedCustomManagementPath(option.value) &&
          !usedIncomingPaths.has(option.value)
      ),
    [usedIncomingPaths]
  )
  const validationError = useMemo(
    () => validateAdvancedCustomConfig(normalizedConfig),
    [normalizedConfig]
  )
  const canFixCatchAllOrder =
    validationError?.message === catchAllOrderErrorMessage
  const modelListRoute = getAdvancedCustomManagementRoute(
    normalizedConfig,
    ADVANCED_CUSTOM_MODEL_LIST_PATH
  )
  const balanceRoute = getAdvancedCustomManagementRoute(
    normalizedConfig,
    ADVANCED_CUSTOM_BALANCE_PATH
  )
  const selectedTemplate = useMemo(
    () =>
      ADVANCED_CUSTOM_TEMPLATE_OPTIONS.find(
        (template) => template.value === templateKey
      ) || ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0],
    [templateKey]
  )

  // Synchronize the draft only when the dialog opens or the source value changes.
  // Route keys are disposable UI identity and do not belong in the saved config.
  // eslint-disable-next-line react-hooks/exhaustive-deps
  useEffect(() => {
    if (!open) return
    const parsed =
      parseAdvancedCustomConfig(value) || createAdvancedCustomConfig()
    const normalized = normalizeAdvancedCustomConfig(parsed)
    setConfig(normalized)
    setRouteKeys(createRouteKeys(normalized.advanced_routes?.length || 0))
    setJsonText(stringifyAdvancedCustomConfig(normalized))
    setJsonError('')
    setActiveTab('forwarding')
    setTemplateConfirmOpen(false)
    const firstForwardingPath = (normalized.advanced_routes || [])
      .map((route) => getRouteIncomingPath(route))
      .find((path) => !isAdvancedCustomManagementPath(path))
    setExpandedRouteGroups(
      firstForwardingPath ? new Set([firstForwardingPath]) : new Set()
    )
  }, [open, value])

  const createRouteKey = () => {
    routeKeyCounterRef.current += 1
    return `advanced-custom-route-${routeKeyCounterRef.current}`
  }

  const createRouteKeys = (count: number) =>
    Array.from({ length: count }, () => createRouteKey())

  const updateRoute = (index: number, patch: Partial<AdvancedCustomRoute>) => {
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      const nextRoutes = [...(next.advanced_routes || [])]
      nextRoutes[index] = { ...nextRoutes[index], ...patch }
      return { ...next, advanced_routes: nextRoutes }
    })
  }

  const replaceRoutes = (
    nextRoutes: AdvancedCustomRoute[],
    nextRouteKeys = allRouteRows.map((routeRow) => routeRow.routeKey)
  ) => {
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return { ...next, advanced_routes: nextRoutes }
    })
    setRouteKeys(nextRouteKeys)
  }

  const addRoute = (incomingPath: string | null) => {
    if (!incomingPath || usedIncomingPaths.has(incomingPath)) return
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return {
        ...next,
        advanced_routes: [
          ...(next.advanced_routes || []),
          {
            ...createAdvancedCustomRoute(),
            incoming_path: incomingPath,
            upstream_path: incomingPath,
          },
        ],
      }
    })
    setRouteKeys((current) => [...current, createRouteKey()])
    setExpandedRouteGroups((current) => new Set(current).add(incomingPath))
  }

  const addRouteForIncomingPath = (incomingPath: string) => {
    const resolvedIncomingPath = incomingPath || '/v1/chat/completions'
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return {
        ...next,
        advanced_routes: [
          ...(next.advanced_routes || []),
          {
            ...createAdvancedCustomRoute(),
            incoming_path: resolvedIncomingPath,
            upstream_path: resolvedIncomingPath,
          },
        ],
      }
    })
    setRouteKeys((current) => [...current, createRouteKey()])
    setExpandedRouteGroups((current) =>
      new Set(current).add(resolvedIncomingPath)
    )
  }

  const removeRoute = (index: number) => {
    setConfig((current) => {
      const next = normalizeAdvancedCustomConfig(current)
      return {
        ...next,
        advanced_routes: (next.advanced_routes || []).filter(
          (_, routeIndex) => routeIndex !== index
        ),
      }
    })
    setRouteKeys((current) =>
      current.filter((_, routeIndex) => routeIndex !== index)
    )
  }

  const updateGroupIncomingPath = (
    group: AdvancedCustomRouteGroup,
    nextIncomingPath: string | null
  ) => {
    const resolvedIncomingPath = nextIncomingPath || '/v1/chat/completions'
    replaceRoutes(
      updateGroupIncomingPathRoutes(routes, group, resolvedIncomingPath)
    )
    setExpandedRouteGroups((current) => {
      const next = new Set(current)
      next.delete(group.incomingPath)
      next.add(resolvedIncomingPath)
      return next
    })
  }

  const moveRouteWithinGroup = (index: number, direction: -1 | 1) => {
    const result = moveRouteWithinGroupRoutes(
      routes,
      allRouteRows,
      index,
      direction
    )
    if (result) replaceRoutes(result.nextRoutes, result.nextRouteKeys)
  }

  const moveRouteToGroupEnd = (index: number) => {
    const result = moveRouteToGroupEndRoutes(routes, allRouteRows, index)
    if (result) replaceRoutes(result.nextRoutes, result.nextRouteKeys)
  }

  const fixCatchAllOrder = () => {
    const result = fixCatchAllOrderRoutes(routes, allRouteRows, routeRows)
    replaceRoutes(result.nextRoutes, result.nextRouteKeys)
  }

  const parseJsonEditorConfig = (): AdvancedCustomConfig | null => {
    const parsed = parseAdvancedCustomConfig(jsonText)
    if (!parsed) {
      setJsonError(t('Invalid JSON'))
      return null
    }

    const error = validateAdvancedCustomConfig(parsed)
    if (error) {
      setJsonError(t(error.message))
      return null
    }

    setJsonError('')
    return parsed
  }

  const switchTab = (nextTab: AdvancedCustomEditorTab) => {
    if (!advancedCustomTabs.has(nextTab)) return
    if (activeTab !== 'json') {
      if (nextTab === 'json') {
        setJsonText(stringifyAdvancedCustomConfig(normalizedConfig))
        setJsonError('')
      }
      setActiveTab(nextTab)
      return
    }

    const parsed = parseJsonEditorConfig()
    if (!parsed) return
    const normalized = normalizeAdvancedCustomConfig(parsed)
    setConfig(normalized)
    setRouteKeys(createRouteKeys(normalized.advanced_routes?.length || 0))
    setActiveTab(nextTab)
  }

  const handleJsonChange = (nextValue: string) => {
    setJsonText(nextValue)
    if (jsonError) setJsonError('')
  }

  const selectTemplate = (nextTemplateKey: string) => {
    const template =
      ADVANCED_CUSTOM_TEMPLATE_OPTIONS.find(
        (option) => option.value === nextTemplateKey
      ) || ADVANCED_CUSTOM_TEMPLATE_OPTIONS[0]
    setTemplateKey(template.value)
    setTemplateConfirmOpen(true)
  }

  const applySelectedTemplate = () => {
    if (!selectedTemplate) return
    const templateRoutes = (selectedTemplate.config.advanced_routes || []).map(
      (route) => ({
        ...route,
        models: [],
      })
    )
    const normalized = replaceAdvancedCustomForwardingRoutes(
      normalizedConfig,
      templateRoutes
    )
    setConfig(normalized)
    setRouteKeys(createRouteKeys(normalized.advanced_routes?.length || 0))
    setJsonText(stringifyAdvancedCustomConfig(normalized))
    setJsonError('')
    setExpandedRouteGroups(
      new Set(templateRoutes.map((route) => getRouteIncomingPath(route)))
    )
    setTemplateConfirmOpen(false)
  }

  const saveConfig = () => {
    if (activeTab === 'json') {
      const parsed = parseJsonEditorConfig()
      if (!parsed) {
        toast.error(t('Please fix JSON errors before saving'))
        return
      }
      onSave(stringifyAdvancedCustomConfig(parsed))
      onOpenChange(false)
      return
    }

    if (validationError) {
      toast.error(t(validationError.message))
      return
    }
    onSave(stringifyAdvancedCustomConfig(normalizedConfig))
    onOpenChange(false)
  }

  return (
    <Dialog
      open={open}
      onOpenChange={onOpenChange}
      title={t('Advanced Custom Routes')}
      description={t('Advanced Custom')}
      contentClassName='flex max-h-[min(90dvh,var(--dialog-available-height))] flex-col gap-0 p-0 sm:max-w-5xl'
      headerClassName='border-b px-6 py-4'
      footerClassName='border-t px-6 py-4'
      contentHeight='70vh'
      footer={
        <>
          <Button
            type='button'
            variant='outline'
            onClick={() => onOpenChange(false)}
          >
            {t('Cancel')}
          </Button>
          <Button variant='brand' type='button' onClick={saveConfig}>
            <Check data-icon='inline-start' />
            {t('Save changes')}
          </Button>
        </>
      }
    >
      <Tabs
        value={activeTab}
        onValueChange={(value) => switchTab(value as AdvancedCustomEditorTab)}
        className='min-w-0 gap-0'
      >
        <div className='border-b px-4 py-3'>
          <TabsList className='grid h-auto w-full grid-cols-2 gap-1 sm:grid-cols-4'>
            <TabsTrigger value='forwarding'>
              <ListTree className='size-4' aria-hidden='true' />
              {t('Forwarding Routes')}
              <Badge variant='outline'>{routeRows.length}</Badge>
            </TabsTrigger>
            <TabsTrigger value='models'>
              <ListTree className='size-4' aria-hidden='true' />
              {t('Model List')}
              <Badge variant='outline'>
                {modelListRoute ? t('Configured') : t('Not configured')}
              </Badge>
            </TabsTrigger>
            <TabsTrigger value='balance'>
              <CircleDollarSign className='size-4' aria-hidden='true' />
              {t('Balance Query')}
              <Badge variant='outline'>
                {balanceRoute ? t('Configured') : t('Not configured')}
              </Badge>
            </TabsTrigger>
            <TabsTrigger value='json'>
              <Code2 className='size-4' aria-hidden='true' />
              {t('Full JSON')}
            </TabsTrigger>
          </TabsList>
        </div>

        <TabsContent value='forwarding' className='flex flex-col gap-4 p-4'>
          <div className='flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between'>
            <div>
              <p className='font-medium'>{t('Forwarding Routes')}</p>
              <p className='text-dim text-[12.5px]'>
                {t('Add routes individually or replace them from a template.')}
              </p>
            </div>
            <div className='flex flex-wrap gap-2'>
              <Combobox
                options={availableIncomingPathOptions}
                value=''
                onValueChange={(incomingPath) => {
                  if (typeof incomingPath === 'string') addRoute(incomingPath)
                }}
                disabled={availableIncomingPathOptions.length === 0}
                className='w-full'
                placeholder={t('Add route')}
              />
              <Select
                value={null}
                onValueChange={(value) => {
                  if (typeof value === 'string') selectTemplate(value)
                }}
              >
                <SelectTrigger size='sm'>
                  <SelectValue placeholder={t('Add template')} />
                </SelectTrigger>
                <SelectContent align='end' alignItemWithTrigger={false}>
                  <SelectGroup>
                    {ADVANCED_CUSTOM_TEMPLATE_OPTIONS.map((template) => (
                      <SelectItem key={template.value} value={template.value}>
                        {t(template.label)}
                      </SelectItem>
                    ))}
                  </SelectGroup>
                </SelectContent>
              </Select>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() => setExpandedRouteGroups(new Set())}
              >
                {t('Collapse all')}
              </Button>
              <Button
                type='button'
                variant='outline'
                size='sm'
                onClick={() =>
                  setExpandedRouteGroups(
                    new Set(routeGroups.map((group) => group.incomingPath))
                  )
                }
              >
                {t('Expand all')}
              </Button>
            </div>
          </div>

          {validationError ? (
            <Alert variant='destructive'>
              <AlertDescription className='flex flex-col gap-2 sm:flex-row sm:items-center sm:justify-between'>
                <span>
                  {validationError.routeIndex !== undefined
                    ? `${t('Route')} ${validationError.routeIndex + 1}: `
                    : ''}
                  {t(validationError.message)}
                </span>
                {canFixCatchAllOrder ? (
                  <Button
                    type='button'
                    variant='outline'
                    size='sm'
                    onClick={fixCatchAllOrder}
                  >
                    {t('Fix order')}
                  </Button>
                ) : null}
              </AlertDescription>
            </Alert>
          ) : null}

          <div className='flex flex-col gap-3'>
            {routeGroups.map((routeGroup) => (
              <Collapsible
                key={routeGroup.incomingPath || 'advanced-custom-empty-path'}
                open={expandedRouteGroups.has(routeGroup.incomingPath)}
                onOpenChange={(expanded) =>
                  setExpandedRouteGroups((current) => {
                    const next = new Set(current)
                    if (expanded) next.add(routeGroup.incomingPath)
                    else next.delete(routeGroup.incomingPath)
                    return next
                  })
                }
                className='rounded-md border'
              >
                <CollapsibleTrigger
                  render={
                    <button
                      type='button'
                      className='hover:bg-muted/50 focus-visible:ring-ring/50 flex min-h-11 w-full items-center gap-3 rounded-md px-3 py-2 text-left outline-none focus-visible:ring-3'
                    />
                  }
                >
                  {expandedRouteGroups.has(routeGroup.incomingPath) ? (
                    <ChevronDown
                      className='size-4 shrink-0'
                      aria-hidden='true'
                    />
                  ) : (
                    <ChevronRight
                      className='size-4 shrink-0'
                      aria-hidden='true'
                    />
                  )}
                  <span className='min-w-0 flex-1'>
                    <span className='flex min-w-0 flex-wrap items-center gap-2'>
                      <span className='truncate font-medium'>
                        {getAdvancedCustomIncomingPathLabel(
                          routeGroup.incomingPath
                        )}
                      </span>
                      <RouteModeBadges
                        routes={routeGroup.routeRows.map(
                          (routeRow) => routeRow.route
                        )}
                      />
                    </span>
                    <span className='text-muted-foreground block truncate font-mono text-xs'>
                      {routeGroup.incomingPath}
                    </span>
                  </span>
                  <Badge variant='outline'>
                    {routeGroup.routeRows.length} {t('Routes')}
                  </Badge>
                </CollapsibleTrigger>
                <CollapsibleContent className='border-t'>
                  <RouteGroupEditor
                    group={routeGroup}
                    usedIncomingPaths={usedIncomingPaths}
                    validationError={validationError}
                    hideHeader
                    onAddRoute={() =>
                      addRouteForIncomingPath(routeGroup.incomingPath)
                    }
                    onIncomingPathChange={(nextIncomingPath) =>
                      updateGroupIncomingPath(routeGroup, nextIncomingPath)
                    }
                    onMoveRoute={(index, direction) =>
                      moveRouteWithinGroup(index, direction)
                    }
                    onMoveRouteToEnd={moveRouteToGroupEnd}
                    onRemoveRoute={removeRoute}
                    onRouteChange={updateRoute}
                  />
                </CollapsibleContent>
              </Collapsible>
            ))}
          </div>
        </TabsContent>

        <TabsContent value='models' className='p-4'>
          <ManagementRouteEditor
            route={modelListRoute}
            path={ADVANCED_CUSTOM_MODEL_LIST_PATH}
            title={ADVANCED_CUSTOM_MODEL_LIST_LABEL}
            description={t(
              'This route is used only by channel management to discover upstream models.'
            )}
            onChange={(route) =>
              setConfig((current) =>
                replaceAdvancedCustomManagementRoute(
                  current,
                  ADVANCED_CUSTOM_MODEL_LIST_PATH,
                  route
                )
              )
            }
          />
        </TabsContent>

        <TabsContent value='balance' className='p-4'>
          <ManagementRouteEditor
            route={balanceRoute}
            path={ADVANCED_CUSTOM_BALANCE_PATH}
            title={ADVANCED_CUSTOM_BALANCE_LABEL}
            description={t(
              'This route is used only by channel management to query the upstream balance.'
            )}
            onChange={(route) =>
              setConfig((current) =>
                replaceAdvancedCustomManagementRoute(
                  current,
                  ADVANCED_CUSTOM_BALANCE_PATH,
                  route
                )
              )
            }
          />
        </TabsContent>

        <TabsContent value='json' className='p-4'>
          <JsonCodeEditor
            value={jsonText}
            onChange={handleJsonChange}
            placeholder={stringifyAdvancedCustomConfig(
              getAdvancedCustomTemplateConfig(templateKey)
            )}
            heightClassName='h-[420px] min-h-[420px] max-h-[420px]'
            aria-invalid={Boolean(jsonError)}
            ariaLabel={t('Advanced text editing')}
          />
          <p className='text-muted-foreground mt-2 text-xs'>
            {t('Edit JSON text directly. Format will be validated on save.')}
          </p>
          {jsonError ? (
            <p className='text-destructive mt-1 text-xs'>{jsonError}</p>
          ) : null}
        </TabsContent>
      </Tabs>

      <ConfirmDialog
        open={templateConfirmOpen}
        onOpenChange={setTemplateConfirmOpen}
        title={t('Replace forwarding routes?')}
        desc={t(
          'This will remove {{removed}} forwarding routes and replace them with the {{template}} template ({{created}} routes). Model list and balance routes will be preserved.',
          {
            removed: routeRows.length,
            created: selectedTemplate?.config.advanced_routes?.length || 0,
            template: selectedTemplate?.label || '',
          }
        )}
        confirmText={t('Replace')}
        handleConfirm={applySelectedTemplate}
      />
    </Dialog>
  )
}
