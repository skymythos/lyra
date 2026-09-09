import { redirect } from 'react-router'

export function clientLoader() {
  return redirect('/workspace/overview')
}
clientLoader.hydrate = true as const

export default function Route() {
  return <a href="/workspace/overview">打开工作区 / Open Workspace</a>
}
