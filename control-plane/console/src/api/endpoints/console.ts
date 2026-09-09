// Console endpoints: apikey / billing / usage / logs
import { apiGet, apiPost, apiPostDownload } from '../client'
import type {
  BillingBalance,
  BillingExportJob,
  BillingExportPeriodType,
  BillingRecord,
  LlmRequestLog,
  LlmRequestLogDetail,
  Paged,
  PaymentMethod,
  Subscription,
} from '../types'

export * from './apikey'
export * from './usage'
export * from './llmHealth'

// ─── Billing ───────────────────────────────────────────────────────────
export async function billingBalance(workspace_id: string): Promise<BillingBalance> {
  return apiGet('/api/v1/billing/balance', { workspace_id }, { withWorkspace: false })
}

export async function billingSubscription(
  workspace_id: string
): Promise<{ workspace_id: string; subscription: Subscription | null }> {
  return apiGet('/api/v1/billing/subscription', { workspace_id }, { withWorkspace: false })
}

export async function billingPaymentMethod(workspace_id: string): Promise<PaymentMethod> {
  return apiGet('/api/v1/billing/payment_method', { workspace_id }, { withWorkspace: false })
}

export async function billingRecords(input: {
  workspace_id: string
  type?: 'all' | BillingRecord['type']
  from?: string
  to?: string
  page?: number
  page_size?: number
}): Promise<Paged<BillingRecord>> {
  return apiGet('/api/v1/billing/records', input, { withWorkspace: false })
}

// Top-up create-session adapter.
//
// Real backend: POST /api/v1/payments/create is the unified payment entry
// point (top-ups + plan purchases + openclaw). When invoked with type=topup
// it returns Stripe's ui_mode=custom fields (session_id + client_secret +
// publishable_key), which we hand to custom Checkout. The aliases below keep
// the downstream payment components decoupled from that platform shape.
//
// Fields returned:
//   payment_id — Platform's local top-up payment id (`ts_...`), used by all
//     subsequent confirm/cancel requests and Stripe return handling.
//   checkout_session_id — Stripe's Checkout Session id (`cs_...`), retained
//     only for Stripe diagnostics; it is not the local payment identity.
//   client_secret / publishable_key — mount <CheckoutElementsProvider>.
export async function billingTopupCheckout(input: {
  workspace_id: string
  amount_usd: number
  billing_email: string
  tax_id?: string
  po_number?: string
}): Promise<{
  payment_id: string
  checkout_session_id: string
  client_secret: string
  publishable_key: string
  expires_at: string
}> {
  const resp = await apiPost<{
    session_id?: string
    payment_id?: string
    checkout_session_id?: string
    checkout_url?: string
    checkout_kind?: string
    client_secret?: string
    publishable_key?: string
    expires_at: string
  }>('/api/v1/payments/create', {
    type: 'topup',
    workspace_id: input.workspace_id,
    amount_usd: input.amount_usd,
    billing_email: input.billing_email,
    tax_id: input.tax_id,
    po_number: input.po_number,
    ui_mode: 'custom'
  })
  const paymentId = resp.payment_id?.trim() ?? ''
  const sessionId = (resp.checkout_session_id ?? resp.session_id)?.trim() ?? ''
  const clientSecret = resp.client_secret?.trim() ?? ''
  const publishableKey = resp.publishable_key?.trim() ?? ''
  if (
    !paymentId.startsWith('ts_') ||
    !sessionId.startsWith('cs_') ||
    !clientSecret ||
    !publishableKey
  ) {
    throw new Error(
      'Stripe checkout configuration is incomplete: payment_id, checkout_session_id, client_secret and publishable_key are required'
    )
  }
  return {
    payment_id: paymentId,
    checkout_session_id: sessionId,
    client_secret: clientSecret,
    publishable_key: publishableKey,
    expires_at: resp.expires_at
  }
}

// Top-up confirm adapter.
//
// Real backend: GET /api/v1/billing/topup/confirm?payment_id=.... Balance credit is
// driven by the checkout.session.completed webhook — this endpoint just
// reports the current order status. We normalize the platform's
// { status: "paid"|"pending"|"failed" } into the legacy
// { status: "posted"|"pending"|"failed" } terminology the payment panel uses.
export interface BillingTopupConfirmResult {
  payment_id: string
  workspace_id: string
  status: 'pending' | 'posted' | 'canceled' | 'failed'
  amount_usd: number
  posted_at: string | null
  invoice_id: string | null
  balance_after_usd: number | null
}

export async function billingTopupConfirm(input: {
  workspace_id: string
  payment_id: string
}): Promise<BillingTopupConfirmResult> {
  const resp = await apiGet<{
    payment_id: string
    workspace_id: string
    status: 'posted' | 'pending' | 'canceled' | 'cancelled' | 'failed' | string
    amount_usd: number
    posted_at?: string | null
    invoice_id?: string | null
    balance_after_usd?: number | null
  }>('/api/v1/billing/topup/confirm', input, { withWorkspace: false })
  const normalized: BillingTopupConfirmResult['status'] =
    resp.status === 'paid' || resp.status === 'posted'
      ? 'posted'
      : resp.status === 'canceled' || resp.status === 'cancelled'
        ? 'canceled'
        : resp.status === 'failed'
          ? 'failed'
          : 'pending'
  return {
    payment_id: resp.payment_id,
    workspace_id: resp.workspace_id,
    status: normalized,
    amount_usd: resp.amount_usd,
    posted_at: resp.posted_at ?? null,
    invoice_id: resp.invoice_id ?? null,
    balance_after_usd: resp.balance_after_usd ?? null
  }
}

export interface BillingTopupCancelResult {
  payment_id: string
  status: 'canceled' | 'posted' | 'failed' | string
}

export async function billingTopupCancel(input: {
  workspace_id: string
  payment_id: string
}): Promise<BillingTopupCancelResult> {
  return apiPost('/api/v1/payments/cancel', input, { withWorkspace: false })
}

export async function billingTopupWaitForPosted(
  input: { workspace_id: string; payment_id: string },
  options: { attempts?: number; intervalMs?: number } = {}
): Promise<BillingTopupConfirmResult> {
  const attempts = options.attempts ?? 12
  const intervalMs = options.intervalMs ?? 750
  let latest: BillingTopupConfirmResult | null = null
  for (let attempt = 0; attempt < attempts; attempt += 1) {
    latest = await billingTopupConfirm(input)
    if (latest.status === 'posted') return latest
    if (latest.status === 'failed') throw new Error('Payment failed')
    if (latest.status === 'canceled') throw new Error('Payment was canceled')
    if (attempt + 1 < attempts) {
      await new Promise(resolve => window.setTimeout(resolve, intervalMs))
    }
  }
  throw new Error('Payment is confirmed and still posting. Check status again shortly.')
}

export async function billingAlertSet(input: {
  workspace_id: string
  balance_alert_usd: number
  balance_alert_notification_interval_hours?: number | null
  balance_alert_notification_max_count?: number | null
}): Promise<BillingBalance> {
  return apiPost('/api/v1/billing/alert/set', input, { withWorkspace: false })
}

export async function billingContactUpdate(input: {
  workspace_id: string
  billing_email?: string
  tax_id?: string
}): Promise<PaymentMethod> {
  return apiPost('/api/v1/billing/contact/update', input, { withWorkspace: false })
}

export async function billingInvoiceUrl(input: {
  workspace_id: string
  invoice_id: string
}): Promise<{ url: string; pdf_url: string; hosted_url: string }> {
  return apiGet('/api/v1/billing/invoice/url', input, { withWorkspace: false })
}

export async function billingTopupStatementExport(input: {
  workspace_id: string
  billing_record_ids: string[]
  format: 'csv' | 'xlsx'
}): Promise<{ blob: Blob; filename: string }> {
  return apiPostDownload('/api/v1/billing/topup/statement/export', input, {
    withWorkspace: false
  })
}

export async function billingPortalSession(input: {
  workspace_id: string
  return_url: string
}): Promise<{ portal_url: string }> {
  return apiPost('/api/v1/billing/portal/session', input, { withWorkspace: false })
}

export async function billingExportCreate(input: {
  workspace_id: string
  period_type: BillingExportPeriodType
  period: string
}): Promise<BillingExportJob> {
  return apiPost('/api/v1/billing/export/create', input, { withWorkspace: false })
}

export async function billingExportList(input: {
  workspace_id: string
  page?: number
  page_size?: number
}): Promise<Paged<BillingExportJob>> {
  return apiGet('/api/v1/billing/export/list', input, { withWorkspace: false })
}

export async function billingExportDownloadUrl(input: {
  workspace_id: string
  export_id: string
}): Promise<{ url: string; expires_at: string }> {
  return apiGet('/api/v1/billing/export/download_url', input, {
    withWorkspace: false,
    cache: 'no-store'
  })
}

export async function billingExportRetry(input: {
  workspace_id: string
  export_id: string
}): Promise<BillingExportJob> {
  return apiPost('/api/v1/billing/export/retry', input, { withWorkspace: false })
}

export async function billingExportDelete(input: {
  workspace_id: string
  export_id: string
}): Promise<{ deleted: boolean }> {
  return apiPost('/api/v1/billing/export/delete', input, { withWorkspace: false })
}

// ─── Logs ──────────────────────────────────────────────────────────────
export async function logsList(input: {
  workspace_id: string
  scope?: 'workspace' | 'self' | 'member'
  q?: string
  status?: 'all' | 'ok' | 'fail'
  time?: '1h' | 'today' | '7d' | '30d' | 'custom'
  from?: string
  to?: string
  member_id?: string
  key_id?: string
  model?: string
  page?: number
  page_size?: number
}): Promise<Paged<LlmRequestLog>> {
  return apiGet('/api/v1/logs/list', input, { withWorkspace: false })
}

export async function logsDetail(input: {
  workspace_id: string
  scope?: 'workspace' | 'self' | 'member'
  member_id?: string
  request_id: string
  execution_id?: string
}): Promise<LlmRequestLogDetail> {
  return apiGet('/api/v1/logs/detail', input, { withWorkspace: false })
}
