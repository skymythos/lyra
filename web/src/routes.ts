import { index, route, type RouteConfig } from '@react-router/dev/routes'
export default [
  index('routes/home.tsx'),
  route('workspace/*', 'routes/workspace.tsx'),
  route('login', 'routes/login.tsx'),
  route('auth/reset', 'routes/reset.tsx'),
  route('auth/oauth/callback', 'routes/oauth.tsx'),
  route('invite/accept', 'routes/invite.tsx'),
  route('console/*', 'routes/legacy-console.tsx'),
  route('*', 'routes/redirect.tsx')
] satisfies RouteConfig
