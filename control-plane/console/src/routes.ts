import { index, route, type RouteConfig } from '@react-router/dev/routes'
export default [
  index('routes/home.tsx'),
  route('workspace/*', 'routes/workspace.tsx'),
  route('login', 'routes/login.tsx'),
  route('setup', 'routes/setup.tsx'),
  route('console/*', 'routes/legacy-console.tsx'),
  route('*', 'routes/redirect.tsx')
] satisfies RouteConfig
