import * as React from 'react'
import { createRoot } from 'react-dom/client'
import { I18nProvider } from '../../src/i18n/I18nProvider'
import ProfileView from '../../src/features/console/views/ProfileView'
import 'tdesign-react/dist/tdesign.css'
import '../../src/styles/globals.css'
createRoot(document.getElementById('root')!).render(<React.StrictMode><I18nProvider initialLocale="en"><ProfileView /></I18nProvider></React.StrictMode>)
