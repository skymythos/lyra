import { Navigate, useLocation } from 'react-router'
export default function Route() {
  const location = useLocation()
  return (
    <Navigate
      replace
      to={location.pathname.replace(/^\/console/, '/workspace') + location.search}
    />
  )
}
