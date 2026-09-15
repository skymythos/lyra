import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Copy, Plus } from 'lucide-react'

import { apikeyReveal } from '@/api/endpoints/apikey'
import { projectList, projectSetStatus } from '@/api/endpoints/project'
import { requestErrorMessage } from '@/api/errors'
import type { Project, ProjectStatus } from '@/api/types'
import { Button } from '@/components/ui/button'
import { Popover, PopoverSurface, PopoverTrigger } from '@/components/ui/popover'
import { DataTableViewport } from '@/components/table/DataTable'
import {
  Badge,
  MessageBar,
  MessageBarBody,
  Table,
  TableBody,
  TableCell,
  TableHeader,
  TableHeaderCell,
  TableRow,
  Text
} from '@/components/ui/display'
import { Field, Input } from '@/components/ui/forms'
import { SegmentedOption } from '@/components/ui/segmented'
import { tokens } from '@/components/ui/tokens'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { MemberAvatar } from '@/features/console/components/MemberAvatar'
import { QueryFilterBar, type QueryFilterTag } from '@/features/console/components/QueryFilterBar'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import {
  readEnumQueryParam,
  readQueryParam,
  replaceManagedQueryParams
} from '@/features/console/state/queryFilterUrl'
import { useUrlFilterState } from '@/features/console/state/useUrlFilterState'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDate } from '@/lib/dateTime'
import { usePlatform } from '@/state/PlatformContext'
import ProjectDrawer from './ProjectDrawer'

const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
}

type ProjectStatusFilter = 'all' | ProjectStatus

interface ProjectFilterState {
  query: string
  description: string
  status: ProjectStatusFilter
}

function projectFiltersFromSearchParams(params: URLSearchParams): ProjectFilterState {
  return {
    query: readQueryParam(params, 'q'),
    description: readQueryParam(params, 'description'),
    status: readEnumQueryParam(params, 'status', ['all', 'active', 'disabled'], 'all')
  }
}

function ProjectMembersCell({
  project,
  copy
}: {
  project: Project
  copy: (zh: string, en: string) => string
}) {
  if (!project.members.length) {
    return (
      <Text size={200} style={{ color: tokens.colorNeutralForeground3 }}>
        {copy('暂无成员', 'No members')}
      </Text>
    )
  }
  return (
    <Popover>
      <PopoverTrigger>
        <button
          type="button"
          className="text-ui-primary flex items-center gap-1.5 text-sm transition-opacity hover:opacity-80">
          <span className="flex -space-x-1.5">
            {project.members.slice(0, 3).map(member => (
              <MemberAvatar key={member.user_id} member={member} size={22} />
            ))}
          </span>
          {copy(`${project.members.length} 位成员`, `${project.members.length} members`)}
        </button>
      </PopoverTrigger>
      <PopoverSurface className="p-2">
        <Text size={200} weight="semibold" className="px-2 py-1">
          {copy(`项目成员（${project.members.length}）`, `Members (${project.members.length})`)}
        </Text>
        <ul className="mt-1 flex flex-col">
          {project.members.map(member => (
            <li
              key={member.user_id}
              className="flex items-center gap-2.5 rounded-ui-sm px-2 py-1.5">
              <MemberAvatar member={member} />
              <span className="flex min-w-0 flex-col">
                <span className="truncate text-sm text-ui-foreground">{member.name}</span>
                {member.email ? (
                  <span className="truncate text-xs text-ui-muted-foreground">{member.email}</span>
                ) : null}
              </span>
            </li>
          ))}
        </ul>
      </PopoverSurface>
    </Popover>
  )
}

function ProjectKeyCell({
  project,
  copiedKeyID,
  onCopy,
  copy
}: {
  project: Project
  copiedKeyID: string | null
  onCopy: (project: Project) => void
  copy: (zh: string, en: string) => string
}) {
  if (!project.key) {
    return (
      <Badge appearance="tint" color="warning">
        {copy('未配 Key', 'No key')}
      </Badge>
    )
  }
  const copied = copiedKeyID === project.key.id
  return (
    <div className="flex items-center gap-2">
      <Text size={200} style={mono}>
        {project.key.request_prefix}
      </Text>
      <Button
        appearance="subtle"
        size="small"
        icon={copied ? <Check className="h-3.5 w-3.5" /> : <Copy className="h-3.5 w-3.5" />}
        title={copy('复制完整密钥', 'Copy full key')}
        onClick={() => onCopy(project)}
      />
    </div>
  )
}

export default function ProjectsView() {
  const { copy, locale } = useI18n()
  const { isAdmin, loading } = usePlatform()
  const client = useQueryClient()
  const {
    applied: appliedFilters,
    draft: draftFilters,
    setDraft: setDraftFilters,
    setSearchParams
  } = useUrlFilterState(projectFiltersFromSearchParams)
  const [creating, setCreating] = useState(false)
  const [managing, setManaging] = useState<Project | null>(null)
  const [actionError, setActionError] = useState('')
  const [copiedKeyID, setCopiedKeyID] = useState<string | null>(null)
  const appliedQuery = appliedFilters.query
  const appliedDescription = appliedFilters.description
  const appliedStatus = appliedFilters.status
  const hasFilters =
    Boolean(appliedQuery.trim()) || Boolean(appliedDescription.trim()) || appliedStatus !== 'all'
  const query = useQuery({
    queryKey: ['projects', appliedQuery, appliedDescription, appliedStatus],
    queryFn: () =>
      projectList({
        q: appliedQuery.trim() || undefined,
        description: appliedDescription.trim() || undefined,
        status: appliedStatus === 'all' ? undefined : appliedStatus
      }),
    enabled: isAdmin
  })

  function applyProjectFilters(next: ProjectFilterState = draftFilters) {
    const normalized: ProjectFilterState = {
      query: next.query,
      description: next.description,
      status: next.status
    }
    setDraftFilters(normalized)
    setSearchParams(
      current =>
        replaceManagedQueryParams(
          current,
          {
            q: normalized.query.trim(),
            description: normalized.description.trim(),
            status: normalized.status
          },
          ['all']
        ),
      { replace: true }
    )
  }

  function restoreProjectStructuredDraft() {
    setDraftFilters(current => ({
      ...current,
      description: appliedDescription,
      status: appliedStatus
    }))
  }

  function removeProjectFilter(id: string) {
    applyProjectFilters({
      ...appliedFilters,
      description: id === 'description' ? '' : appliedDescription,
      status: id === 'status' ? 'all' : appliedStatus
    })
  }

  const projectFilterTags: QueryFilterTag[] = [
    ...(appliedDescription.trim()
      ? [
          {
            id: 'description',
            label: copy('描述', 'Description'),
            value: appliedDescription.trim()
          }
        ]
      : []),
    ...(appliedStatus !== 'all'
      ? [
          {
            id: 'status',
            label: copy('状态', 'Status'),
            value: appliedStatus === 'active' ? copy('启用', 'Active') : copy('停用', 'Disabled')
          }
        ]
      : [])
  ]
  const statusToggle = useMutation({
    // Success and failure toasts fire inside the endpoint wrapper.
    mutationFn: (input: Parameters<typeof projectSetStatus>[0]) => projectSetStatus(input),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['projects'] })
      // The project key flips with its project in the same write; drop the
      // cached key rows so the drawer badge cannot show the previous status.
      void client.invalidateQueries({ queryKey: ['apikey/list'] })
      void client.invalidateQueries({ queryKey: ['platform/apikeys'] })
    }
  })

  function refreshManaged() {
    void client.invalidateQueries({ queryKey: ['projects'] })
    void client.invalidateQueries({ queryKey: ['apikey/list'] })
  }

  async function copyProjectKey(project: Project) {
    if (!project.key) return
    setActionError('')
    try {
      const result = await apikeyReveal({ key_id: project.key.id })
      if (!result.full_secret) throw new Error('secret unavailable')
      const copied = await copyTextToClipboard(result.full_secret)
      if (!copied.ok) throw new Error('clipboard unavailable')
      setCopiedKeyID(project.key.id)
      setTimeout(() => setCopiedKeyID(current => (current === project.key?.id ? null : current)), 2000)
    } catch (caught) {
      // Only API-returned messages are surfaced; local clipboard/secret
      // failures fall back to the fixed copy.
      setActionError(
        requestErrorMessage(
          caught,
          locale === 'zh' ? 'zh-CN' : 'en-US',
          copy('复制密钥失败，请重试。', 'Could not copy the key. Try again.')
        )
      )
    }
  }

  if (loading) return <Text>{copy('正在读取权限…', 'Loading permissions…')}</Text>
  if (!isAdmin)
    return (
      <MessageBar intent="error">
        <MessageBarBody>
          {copy('只有管理员可以管理项目。', 'Only admins can manage projects.')}
        </MessageBarBody>
      </MessageBar>
    )

  const projects = query.data?.projects ?? []
  return (
    <>
      <ConsolePageHeader
        title={copy('项目管理', 'Projects')}
        actions={
          <Button appearance="primary" icon={<Plus />} onClick={() => setCreating(true)}>
            {copy('创建项目', 'Create project')}
          </Button>
        }
      />
      <ConsoleSection fillViewport>
        <div className="flex min-h-0 flex-1 flex-col gap-6">
          {query.isError ? (
            <MessageBar intent="error">
              <MessageBarBody>
                {copy('项目列表加载失败，请刷新后重试。', 'Could not load projects. Refresh and try again.')}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          <ErrorDialog error={actionError || null} onClose={() => setActionError('')} />
          <QueryFilterBar
              appliedFiltersLabel={copy('已应用', 'Applied')}
              applyLabel={copy('应用筛选', 'Apply filters')}
              clearAllLabel={copy('清除全部', 'Clear all')}
              closeLabel={copy('关闭筛选', 'Close filters')}
              overflowFiltersLabel={copy('个更多筛选', 'more filters')}
              filterHeading={copy('高级筛选', 'Advanced filters')}
              filterLabel={copy('筛选', 'Filters')}
              loading={query.isFetching}
              resetLabel={copy('重置', 'Reset')}
              searchLabel={copy('查询', 'Search')}
              searchPlaceholder={copy('搜索项目名', 'Search project name')}
              searchValue={draftFilters.query}
              tags={projectFilterTags}
              onApply={() => applyProjectFilters()}
              onCancelFilters={restoreProjectStructuredDraft}
              onClearAll={() =>
                applyProjectFilters({ query: '', description: '', status: 'all' })
              }
              onFilterOpen={restoreProjectStructuredDraft}
              onRemoveFilter={removeProjectFilter}
              onResetFilters={() =>
                setDraftFilters(current => ({
                  ...current,
                  description: '',
                  status: 'all'
                }))
              }
              onSearchValueChange={value =>
                setDraftFilters(current => ({ ...current, query: value }))
              }
              filterContent={
                <>
                  <Field label={copy('描述', 'Description')}>
                    <Input
                      value={draftFilters.description}
                      placeholder={copy('搜索项目描述', 'Search project description')}
                      onChange={(_, data) =>
                        setDraftFilters(current => ({ ...current, description: data.value }))
                      }
                    />
                  </Field>
                  <Field label={copy('状态', 'Status')}>
                    <div
                      role="radiogroup"
                      aria-label={copy('状态', 'Status')}
                      className="flex w-full rounded-ui-md bg-ui-secondary p-0.5">
                      <SegmentedOption
                        value="all"
                        size="sm"
                        current={draftFilters.status}
                        label={copy('全部', 'All')}
                        onSelect={status => setDraftFilters(current => ({ ...current, status }))}
                      />
                      <SegmentedOption
                        value="active"
                        size="sm"
                        current={draftFilters.status}
                        label={copy('启用', 'Active')}
                        onSelect={status => setDraftFilters(current => ({ ...current, status }))}
                      />
                      <SegmentedOption
                        value="disabled"
                        size="sm"
                        current={draftFilters.status}
                        label={copy('停用', 'Disabled')}
                        onSelect={status => setDraftFilters(current => ({ ...current, status }))}
                      />
                    </div>
                  </Field>
                </>
              }
            />
          <ConsolePanel style={{ minHeight: 0, overflow: 'hidden', padding: 0 }}>
            <DataTableViewport aria-label={copy('项目列表', 'Project list')}>
              <Table className="table-fixed" style={{ minWidth: 920 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className="w-[22%]">{copy('项目', 'Project')}</TableHeaderCell>
                    <TableHeaderCell className="w-[16%]">{copy('成员', 'Members')}</TableHeaderCell>
                    <TableHeaderCell className="w-[26%]">{copy('API Key', 'API Key')}</TableHeaderCell>
                    <TableHeaderCell className="w-[12%]">{copy('创建时间', 'Created')}</TableHeaderCell>
                    <TableHeaderCell className="w-[10%]">{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell className="w-[14%]">{copy('操作', 'Actions')}</TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {query.isLoading ? (
                    <TableRow>
                      <TableCell colSpan={6}>
                        <Text>{copy('正在加载…', 'Loading…')}</Text>
                      </TableCell>
                    </TableRow>
                  ) : projects.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={6}>
                        <Text>
                          {hasFilters
                            ? copy('没有符合筛选条件的项目。', 'No projects match these filters.')
                            : copy('还没有项目。', 'No projects yet.')}
                        </Text>
                      </TableCell>
                    </TableRow>
                  ) : (
                    projects.map(project => (
                      <TableRow key={project.id}>
                        <TableCell>
                          <Text weight="semibold">{project.name}</Text>
                        </TableCell>
                        <TableCell>
                          <ProjectMembersCell project={project} copy={copy} />
                        </TableCell>
                        <TableCell>
                          <ProjectKeyCell
                            project={project}
                            copiedKeyID={copiedKeyID}
                            onCopy={projectToCopy => void copyProjectKey(projectToCopy)}
                            copy={copy}
                          />
                        </TableCell>
                        <TableCell className="font-mono">
                          {formatBrowserDate(project.created_at)}
                        </TableCell>
                        <TableCell>
                          <Badge
                            appearance="tint"
                            color={project.status === 'active' ? 'success' : 'danger'}>
                            {project.status === 'active'
                              ? copy('启用', 'Active')
                              : copy('停用', 'Disabled')}
                          </Badge>
                        </TableCell>
                        <TableCell>
                          <div className="flex items-center gap-3">
                            <Button
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              onClick={() => setManaging(project)}>
                              {copy('编辑', 'Edit')}
                            </Button>
                            <Button
                              variant="link"
                              size="small"
                              className="h-auto px-0 hover:no-underline hover:opacity-80"
                              disabled={
                                statusToggle.isPending &&
                                statusToggle.variables?.project_id === project.id
                              }
                              onClick={() =>
                                statusToggle.mutate({
                                  project_id: project.id,
                                  status: project.status === 'active' ? 'disabled' : 'active'
                                })
                              }>
                              {project.status === 'active'
                                ? copy('停用', 'Disable')
                                : copy('启用', 'Enable')}
                            </Button>
                          </div>
                        </TableCell>
                      </TableRow>
                    ))
                  )}
                </TableBody>
              </Table>
            </DataTableViewport>
          </ConsolePanel>
          {creating ? (
            <ProjectDrawer
              mode="create"
              onClose={() => setCreating(false)}
              onSaved={refreshManaged}
            />
          ) : null}
          {managing ? (
            <ProjectDrawer
              mode="manage"
              project={projects.find(item => item.id === managing.id) ?? managing}
              onClose={() => setManaging(null)}
              onSaved={refreshManaged}
            />
          ) : null}
        </div>
      </ConsoleSection>
    </>
  )
}
