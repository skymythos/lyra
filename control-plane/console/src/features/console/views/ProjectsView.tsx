import { useState } from 'react'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { Check, Copy, Plus } from 'lucide-react'

import { apikeyReveal } from '@/api/endpoints/apikey'
import { projectList, projectSetStatus } from '@/api/endpoints/project'
import type { Project } from '@/api/types'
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
import { tokens } from '@/components/ui/tokens'
import { ErrorDialog } from '@/components/ui/ErrorDialog'
import { ConsolePanel } from '@/features/console/components/ConsolePanel'
import { MemberAvatar } from '@/features/console/components/MemberAvatar'
import { ConsolePageHeader, ConsoleSection } from '@/features/console/layout/ConsoleLayout'
import { useI18n } from '@/i18n/I18nProvider'
import { copyTextToClipboard } from '@/lib/clipboard'
import { formatBrowserDate } from '@/lib/dateTime'
import { usePlatform } from '@/state/PlatformContext'
import ProjectDrawer from './ProjectDrawer'

const mono: React.CSSProperties = {
  fontFamily: tokens.fontFamilyMonospace,
  fontVariantNumeric: 'tabular-nums'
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
      <Badge appearance="tint" color={project.key.status === 'active' ? 'success' : 'danger'}>
        {project.key.status === 'active' ? copy('启用', 'Active') : copy('停用', 'Disabled')}
      </Badge>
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
  const { copy } = useI18n()
  const { isAdmin, loading } = usePlatform()
  const client = useQueryClient()
  const [creating, setCreating] = useState(false)
  const [managing, setManaging] = useState<Project | null>(null)
  const [actionError, setActionError] = useState('')
  const [copiedKeyID, setCopiedKeyID] = useState<string | null>(null)
  const query = useQuery({
    queryKey: ['projects'],
    queryFn: projectList,
    enabled: isAdmin
  })
  const statusToggle = useMutation({
    mutationFn: projectSetStatus,
    onSuccess: () => {
      setActionError('')
      void client.invalidateQueries({ queryKey: ['projects'] })
    },
    onError: () => {
      setActionError(
        copy('项目状态更新失败，请刷新后重试。', 'Could not update project status. Refresh and try again.')
      )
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
    } catch {
      setActionError(copy('复制密钥失败，请重试。', 'Could not copy the key. Try again.'))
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
        <div className="flex min-h-0 flex-col gap-4">
          <p className="text-sm text-ui-muted-foreground">
            {copy(
              '项目是共享 API Key 的分组：每个项目最多一把 Key，绑定成员后成员可在自己的 Key 页复制使用；项目停用后其 Key 同步失效。',
              'A project groups a shared API key: one key per project at most. Bound members can copy it from their own key page; disabling a project disables its key.'
            )}
          </p>
          {query.isError ? (
            <MessageBar intent="error">
              <MessageBarBody>
                {copy('项目列表加载失败，请刷新后重试。', 'Could not load projects. Refresh and try again.')}
              </MessageBarBody>
            </MessageBar>
          ) : null}
          <ErrorDialog error={actionError || null} onClose={() => setActionError('')} />
          <ConsolePanel style={{ minHeight: 0, overflow: 'hidden', padding: 0 }}>
            <DataTableViewport aria-label={copy('项目列表', 'Project list')}>
              <Table className="table-fixed" style={{ minWidth: 1080 }}>
                <TableHeader>
                  <TableRow>
                    <TableHeaderCell className="w-[16%]">{copy('项目', 'Project')}</TableHeaderCell>
                    <TableHeaderCell className="w-[20%]">{copy('描述', 'Description')}</TableHeaderCell>
                    <TableHeaderCell className="w-[8%]">{copy('状态', 'Status')}</TableHeaderCell>
                    <TableHeaderCell className="w-[22%]">
                      {copy('API Key（脱敏）', 'API Key (masked)')}
                    </TableHeaderCell>
                    <TableHeaderCell className="w-[12%]">{copy('成员', 'Members')}</TableHeaderCell>
                    <TableHeaderCell className="w-[10%]">{copy('创建时间', 'Created')}</TableHeaderCell>
                    <TableHeaderCell className="w-[12%]">{copy('操作', 'Actions')}</TableHeaderCell>
                  </TableRow>
                </TableHeader>
                <TableBody>
                  {query.isLoading ? (
                    <TableRow>
                      <TableCell colSpan={7}>
                        <Text>{copy('正在加载…', 'Loading…')}</Text>
                      </TableCell>
                    </TableRow>
                  ) : projects.length === 0 ? (
                    <TableRow>
                      <TableCell colSpan={7}>
                        <Text>{copy('还没有项目。', 'No projects yet.')}</Text>
                      </TableCell>
                    </TableRow>
                  ) : (
                    projects.map(project => (
                      <TableRow key={project.id}>
                        <TableCell>
                          <Text weight="semibold">{project.name}</Text>
                        </TableCell>
                        <TableCell>
                          <Text
                            size={200}
                            style={{
                              color: project.description
                                ? tokens.colorNeutralForeground2
                                : tokens.colorNeutralForeground3
                            }}>
                            {project.description || '—'}
                          </Text>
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
                          <ProjectKeyCell
                            project={project}
                            copiedKeyID={copiedKeyID}
                            onCopy={projectToCopy => void copyProjectKey(projectToCopy)}
                            copy={copy}
                          />
                        </TableCell>
                        <TableCell>
                          <ProjectMembersCell project={project} copy={copy} />
                        </TableCell>
                        <TableCell className="font-mono">
                          {formatBrowserDate(project.created_at)}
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
