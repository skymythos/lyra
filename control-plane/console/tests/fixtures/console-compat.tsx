import * as React from 'react'
import { createRoot } from 'react-dom/client'
import { MemoryRouter } from 'react-router-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { I18nProvider } from '../../src/i18n/I18nProvider'
import SupplyView from '../../src/features/console/views/SupplyView'
import RoutingView from '../../src/features/console/views/RoutingView'
import ApiKeysView from '../../src/features/console/views/ApiKeysView'
import 'tdesign-react/dist/tdesign.css'
import '../../src/styles/globals.css'
const query = new QueryClient({defaultOptions:{queries:{retry:false}}})
function Fixture() {
  const [page,setPage] = React.useState<'supply'|'models'|'routing'|'keys'>('supply')
  return <><nav><button onClick={()=>setPage('supply')}>Supply fixture</button><button onClick={()=>setPage('models')}>Models fixture</button><button onClick={()=>setPage('routing')}>Routing fixture</button><button onClick={()=>setPage('keys')}>Keys fixture</button></nav>{page==='supply'?<SupplyView mode="providers"/>:page==='models'?<SupplyView mode="models"/>:page==='routing'?<RoutingView/>:<ApiKeysView/>}</>
}
createRoot(document.getElementById('root')!).render(<React.StrictMode><QueryClientProvider client={query}><MemoryRouter><I18nProvider initialLocale="en"><Fixture /></I18nProvider></MemoryRouter></QueryClientProvider></React.StrictMode>)
