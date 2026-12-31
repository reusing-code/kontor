import { z } from "zod/v4"
import type { Page } from "@/lib/api"

// API response shapes are plain types (they mirror the Go structs: a field
// with omitempty is optional); zod schemas exist only for the form inputs that
// are validated at runtime.

export type LedgerSourceType = "dkb.csv" | "comdirect.csv" | "enablebanking"
// what a file import can be parsed as; enablebanking comes only from a bank sync
export type LedgerFileSourceType = Exclude<LedgerSourceType, "enablebanking">

export type LedgerReviewStatus = "needsReview" | "confirmed"
export type LedgerCategorizationSource = "none" | "keyword" | "manual"

// The balance is derived from the newest snapshot (asOf, source) plus the
// transactions booked after it; driftMinor compares that snapshot with the one
// before it plus the transactions in between (missing or duplicated rows).
export interface LedgerAccountBalance {
  currentMinor: number
  snapshotMinor: number
  asOf: string
  // a LedgerSourceType or "manual"
  source: string
  driftMinor?: number
  previousAsOf?: string
}

export interface LedgerAccount {
  id: string
  name: string
  bank: string
  iban?: string
  currency: string
  createdAt: string
  updatedAt: string
  balance?: LedgerAccountBalance
}

export const emailProcessedActions = ["keep", "move", "delete"] as const
export const emailProcessedActionSchema = z.enum(emailProcessedActions)
export type EmailProcessedAction = (typeof emailProcessedActions)[number]

// how the IMAP connection is encrypted: implicit TLS, a STARTTLS upgrade, or
// none (clear text, only on explicit choice)
export const emailSecurityModes = ["tls", "starttls", "none"] as const
export const emailSecuritySchema = z.enum(emailSecurityModes)
export type EmailSecurity = (typeof emailSecurityModes)[number]

// the port the server uses for an empty port field
export function defaultImapPort(security: EmailSecurity): number {
  return security === "tls" ? 993 : 143
}

export interface LedgerEmailAccount {
  id: string
  name: string
  imapHost: string
  imapPort: number
  username: string
  security: EmailSecurity
  folder: string
  // what happens in the mailbox to processed emails of folder
  processedAction?: EmailProcessedAction
  processedFolder?: string
  scanSince: string
  lastScanAt?: string
  lastScanStatusMessage?: string
  scanResumePending?: boolean
  // processed emails the mail server refused to move or delete until Kontor
  // stopped trying
  mailboxActionsGivenUp: number
  createdAt: string
  updatedAt: string
}

export const ledgerEmailAccountInputSchema = z.object({
  name: z.string().min(1),
  imapHost: z.string().min(1),
  // 0: the default port of the security mode
  imapPort: z.number().int().min(0).max(65535).default(0),
  username: z.string().min(1),
  // empty when editing: the stored password is kept
  password: z.string().optional(),
  security: emailSecuritySchema.default("tls"),
  folder: z.string().trim().min(1),
  processedAction: emailProcessedActionSchema.default("keep"),
  processedFolder: z.string().trim().default(""),
  scanSince: z.string().min(1),
}).superRefine((data, ctx) => {
  if (data.processedAction !== "move") return
  if (!data.processedFolder) {
    ctx.addIssue({ code: "custom", path: ["processedFolder"], message: "ledger.email.processed.targetRequired" })
  } else if (data.processedFolder === data.folder) {
    ctx.addIssue({ code: "custom", path: ["processedFolder"], message: "ledger.email.processed.targetSame" })
  }
})

export type LedgerEmailAccountInput = z.infer<typeof ledgerEmailAccountInputSchema>

export interface LedgerEmailOrderItem {
  name: string
  quantity: number
  unitPriceMinor: number
  totalPriceMinor: number
}

export type LedgerEmailOrderMatchStatus = "unmatched" | "matched" | "rejected"

export interface LedgerEmailOrder {
  id: string
  emailAccountId: string
  importerId: string
  externalOrderId?: string
  orderDate: string
  totalMinor: number
  currency: string
  merchant?: string
  paymentMethod?: string
  items?: LedgerEmailOrderItem[]
  emailMessageId?: string
  emailSubject?: string
  matchStatus: LedgerEmailOrderMatchStatus
  linkedTransactionIds?: string[]
  createdAt: string
  updatedAt: string
}

export interface LedgerEmailOrderLinkInput {
  transactionIds: string[]
}

export interface LedgerEmailScanResult {
  emailsScanned: number
  ordersFound: number
  ordersNew: number
  ordersLinked: number
  warnings?: string[]
  orders?: LedgerEmailOrder[]
  partial?: boolean
  skipped?: number
  // drafts created in the Kontor inbox
  draftsCreated: number
  // emails the header router skipped without reading the body
  routedOut: number
}

export type LedgerEmailLinkEntityType = "contract" | "purchase" | "cost"

// The email an entity was created from (through the draft inbox).
export interface LedgerEmailLink {
  entityType: LedgerEmailLinkEntityType
  entityId: string
  emailAccountId: string
  accountName: string
  messageId?: string
  subject?: string
  from?: string
  date?: string
  createdAt: string
}

export interface LedgerEmailScanStatus {
  state: "idle" | "running" | "done" | "partial" | "failed"
  trigger?: "manual" | "scheduled" | "upload"
  startedAt?: string
  finishedAt?: string
  emailsScanned: number
  ordersNew: number
  ordersLinked: number
  skipped: number
  draftsCreated: number
  routedOut: number
  warnings: string[]
  error?: string
  // the folder has more emails than one scan reads; the next scan continues
  more?: boolean
  // the scheduler continues the scan shortly
  resumes?: boolean
}

export interface LedgerCategory {
  id: string
  name: string
  parentId?: string
  matchWords: string[]
  createdAt: string
  updatedAt: string
}

export const ledgerCategoryInputSchema = z.object({
  name: z.string().min(1),
  parentId: z.string().uuid().optional(),
  matchWords: z.array(z.string()).default([]),
})

export type LedgerCategoryInput = z.infer<typeof ledgerCategoryInputSchema>

// A part of a transaction booked to another category; the rest of the amount
// keeps the transaction's own category. categoryId is only missing after the
// category was deleted.
export interface LedgerTransactionSplit {
  amountMinor: number
  categoryId?: string
  note?: string
}

export interface LedgerTransactionReference {
  type: "purchase" | "contract" | "vehicle" | "cost"
  targetId: string
}

export interface LedgerTransaction {
  id: string
  accountId: string
  categoryId?: string
  splits?: LedgerTransactionSplit[]
  specialCategory?: string
  transferPairTransactionId?: string
  bookingDate: string
  valueDate?: string
  amountMinor: number
  currency: string
  counterpartyName?: string
  counterpartyIban?: string
  purpose?: string
  bankReference?: string
  reviewStatus: LedgerReviewStatus
  categorizationSource: LedgerCategorizationSource
  note?: string
  links?: string[]
  references?: LedgerTransactionReference[]
  emailOrderIds?: string[]
  sourceType: LedgerSourceType
  importBatchId: string
  fingerprint: string
  createdAt: string
  updatedAt: string
}

export interface LedgerTransferCandidate {
  transaction: LedgerTransaction
  accountName: string
  dateDeltaDays: number
  ibanMatch: boolean
}

export interface LedgerTransferCandidatesResult {
  items: LedgerTransferCandidate[]
}

export interface LedgerEmailOrderCandidate {
  transaction: LedgerTransaction
  accountName: string
  dateDeltaDays?: number
  amountComparable: boolean
}

export interface LedgerEmailOrderConversion {
  currency: string
  totalMinor: number
  rate: number
  rateDate: string
}

export interface LedgerEmailOrderCandidatesResult {
  items: LedgerEmailOrderCandidate[]
  beforeDays: number
  afterDays: number
  conversions?: LedgerEmailOrderConversion[]
  unconvertedCurrencies?: string[]
}

export interface LedgerTransferLinkInput {
  pairedTransactionId: string
}

// Linking always returns the paired transaction; unlinking only when the
// paired side still exists.
export interface LedgerTransferLinkResult {
  transaction: LedgerTransaction
  pairedTransaction?: LedgerTransaction
}

export interface LedgerTransactionDetailsInput {
  note?: string
  links: string[]
}

export interface LedgerImportBatch {
  id: string
  accountId: string
  sourceType: LedgerSourceType
  parserVersion: string
  // empty for a bank sync
  filename: string
  fileSha256: string
  // importing and undoing: only a part of the rows is stored
  status: "parsed" | "importing" | "committed" | "failed" | "undoing"
  totalRows: number
  importedRows: number
  duplicateRows: number
  errorRows: number
  warnings?: string[]
  createdAt: string
  updatedAt: string
}

export interface LedgerPreviewRow {
  bookingDate: string
  valueDate?: string
  amountMinor: number
  currency: string
  counterpartyName?: string
  counterpartyIban?: string
  purpose?: string
  bankReference?: string
}

export interface LedgerPreviewTransaction {
  row: LedgerPreviewRow
  fingerprint: string
  isDuplicate: boolean
  suggestedCategoryId?: string
  suggestedCategoryName?: string
  reviewStatus: LedgerReviewStatus
  categorizationSource: LedgerCategorizationSource
}

export interface LedgerPreviewResult {
  previewId: string
  sourceType: LedgerFileSourceType
  filename: string
  fileSha256: string
  accountId?: string
  iban?: string
  bankName?: string
  transactions: LedgerPreviewTransaction[]
  totalRows: number
  newRows: number
  duplicateRows: number
  warnings?: string[]
  balance?: { amountMinor: number; asOf: string }
  expiresAt: string
}

export interface LedgerCommitResult {
  batchId: string
  accountId: string
  importedRows: number
  duplicateRows: number
}

// closingMinor is the balance after the page's newest transaction (top),
// openingMinor the balance before its oldest one (bottom).
export interface LedgerPageBalance {
  closingMinor: number
  openingMinor: number
}

// A page of one account's transactions; total counts the matches on all pages.
export interface LedgerTransactionsPage extends Page<LedgerTransaction> {
  // only in the default order, and with a balance snapshot
  pageBalance?: LedgerPageBalance
  accountBalance?: LedgerAccountBalance
}

// A page of the cross-account list; total counts the matches on all pages.
export type LedgerTransactionList = Page<LedgerTransaction>

export const ledgerSuggestionConfidences = ["high", "medium", "low"] as const
export type LedgerSuggestionConfidence = (typeof ledgerSuggestionConfidences)[number]

export interface LedgerSuggestion {
  categoryId: string
  confidence: LedgerSuggestionConfidence
  matchWord?: string
}

export interface LedgerReviewQueueItem extends LedgerTransaction {
  suggestion?: LedgerSuggestion
}

// A page of the review queue; total is the size of the whole queue.
export type LedgerReviewQueuePage = Page<LedgerReviewQueueItem>

export interface LedgerSuggestionRunResult {
  candidates: number
  ruleMatched: number
  suggested: number
  noSuggestion: number
  remaining: number
  partial: boolean
  warnings: string[]
}

export interface LedgerRecurringRunResult {
  groups: number
  created: number
  skipped: number
}

export interface LedgerSuggestionStatus {
  running: boolean
}

export interface LedgerBatchReviewItem {
  transactionId: string
  categoryId: string
  addMatchWords?: string[]
}

export type LedgerBatchReviewFailureCode = "not_found" | "transfer_linked" | "internal_error"

export interface LedgerBatchReviewResult {
  reviewed: number
  failed: Array<{ transactionId: string; code: LedgerBatchReviewFailureCode }>
}

export interface LedgerReviewResult {
  transaction: LedgerTransaction
  category?: LedgerCategory
}

// categoryId and newCategory are mutually exclusive
export interface LedgerReviewInput {
  categoryId?: string
  newCategory?: LedgerCategoryInput
  addMatchWords: string[]
}

export const ledgerAccountInputSchema = z.object({
  name: z.string().min(1),
  bank: z.string().min(1),
  iban: z.string().optional(),
  currency: z.string().min(1).default("EUR"),
})

export type LedgerAccountInput = z.infer<typeof ledgerAccountInputSchema>

// What editing an account may change; IBAN and currency are fixed.
export const ledgerAccountUpdateInputSchema = z.object({
  name: z.string().trim().min(1).max(200),
  bank: z.string().trim().min(1).max(200),
})

export type LedgerAccountUpdateInput = z.infer<typeof ledgerAccountUpdateInputSchema>

// What deleting an account removes (GET /ledger/accounts/{id}/delete-summary).
export interface LedgerAccountDeleteSummary {
  transactions: number
  imports: number
  references: number
  transfers: number
  emailOrders: number
  bankAccounts: Array<{ connectionId: string; bank: string; uid: string; name: string; iban: string }>
}

export interface LedgerImportDeleteSummary {
  transactions: number
  references: number
  transfers: number
  emailOrders: number
  reviewed: number
  split: number
}

// accountId and newAccount are mutually exclusive
export interface LedgerCommitRequest {
  accountId?: string
  newAccount?: LedgerAccountInput
}

export interface BankInfo {
  name: string
  country: string
  logo: string
  verified: boolean
  maxConsentDays: number
}

export type BankConnectionStatus = "active" | "expiring" | "expired"

export interface BankAccount {
  uid: string
  iban: string
  currency: string
  name: string
  ledgerAccountId?: string
  mapped: boolean
  lastSyncAt?: string
  lastSyncAttemptAt?: string
  lastSyncStatus: string
  statusMessage: string
  lastImported: number
  lastDuplicates: number
  lastBalanceStatus?: "ok" | "unavailable" | "error"
}

export interface BankConnection {
  id: string
  aspspName: string
  aspspCountry: string
  authorizedAt: string
  expiresAt: string
  status: BankConnectionStatus
  // false for a consent from before balances were requested
  balancesRequested: boolean
  accounts: BankAccount[]
}

export interface BankAuthorizeInput {
  aspspName: string
  aspspCountry: string
}

export interface BankSyncAccountResult {
  uid: string
  status: string
  imported: number
  duplicates: number
  skippedNotBooked: number
  skippedCurrency: number
  skippedInvalid: number
}

export interface BankSyncSummary {
  imported: number
  duplicates: number
  accounts: BankSyncAccountResult[]
}

export interface LedgerManualBalanceInput {
  amountMinor: number
  asOf: string
}

// An inclusive booking-date range of the analyses; an omitted end is left to
// the server (from = the first booking, to = today).
export interface LedgerAnalysisRange {
  from?: string
  to?: string
}

export interface LedgerSpendingSeries {
  kind: "category" | "uncategorized" | "direct"
  categoryId?: string
  name: string
  amountsMinor: number[]
  totalMinor: number
}

// Monthly spending per series; with parentCategoryId the amounts are signed.
export interface LedgerSpendingAnalysis {
  from: string
  to: string
  months: string[]
  parentCategoryId?: string
  series: LedgerSpendingSeries[]
  totalsMinor: number[]
  excludedCurrencies: string[]
}

// Monthly income, expenses and their difference; expensesMinor equals the
// totals of the top-level spending analysis.
export interface LedgerCashFlowAnalysis {
  from: string
  to: string
  months: string[]
  incomeMinor: number[]
  expensesMinor: number[]
  netMinor: number[]
  excludedCurrencies: string[]
}

export interface LedgerBreakdownChild {
  kind: "category" | "direct"
  // for direct the parent's ID
  categoryId: string
  // empty for direct
  name: string
  amountMinor: number
}

export interface LedgerBreakdownCategory {
  kind: "category" | "uncategorized"
  categoryId?: string
  name: string
  amountMinor: number
  // empty for uncategorized; they sum to amountMinor
  children: LedgerBreakdownChild[]
}

// The spending of the whole range per top-level category and its direct
// children, netted over the range: a child with a net inflow is left out
// (counted in droppedInflows) and does not lower its parent.
export interface LedgerCategoryBreakdown {
  from: string
  to: string
  totalMinor: number
  categories: LedgerBreakdownCategory[]
  droppedInflows: number
  excludedCurrencies: string[]
}

export interface LedgerRankedCategory {
  kind: "category" | "uncategorized"
  categoryId?: string
  name: string
  parentName?: string
  amountMinor: number
}

export interface LedgerRankedCounterparty {
  name: string
  // transactions without a counterparty name, as one entry
  unknown?: boolean
  amountMinor: number
}

export interface LedgerRankingAnalysis {
  from: string
  to: string
  categories: LedgerRankedCategory[]
  counterparties: LedgerRankedCounterparty[]
  excludedCurrencies: string[]
}

export interface LedgerNetWorthAccount {
  accountId: string
  name: string
  valuesMinor: number[]
}

export interface LedgerNetWorthExcluded {
  accountId: string
  name: string
  reason: "no_balance" | "currency"
  // only for reason currency
  currency?: string
}

// Balances of the EUR accounts that have a balance at each date, and their
// sum; the other accounts are listed in excludedAccounts.
export interface LedgerNetWorthAnalysis {
  from: string
  to: string
  dates: string[]
  totalMinor: number[]
  accounts: LedgerNetWorthAccount[]
  excludedAccounts: LedgerNetWorthExcluded[]
}
