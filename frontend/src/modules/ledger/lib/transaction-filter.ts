import { parsePageParam } from "@/lib/pagination"
import { isISODate } from "@/modules/ledger/lib/analysis-range"
import type { LedgerCategory, LedgerReviewStatus } from "@/modules/ledger/types"

export const ledgerTransactionDirections = ["in", "out"] as const
// "date" (newest first) is the default and never in the URL
export const ledgerTransactionSorts = ["date", "date_asc", "amount", "amount_asc", "counterparty"] as const

// The filters and the order of a transaction list, named like the parameters
// of the API; the URL holds the same names. Absent = not filtered.
export interface LedgerTransactionFilter {
  q?: string
  categoryId?: string
  uncategorized?: true
  reviewStatus?: LedgerReviewStatus
  dateFrom?: string
  dateTo?: string
  // absolute amounts in minor units
  minAmount?: number
  maxAmount?: number
  direction?: (typeof ledgerTransactionDirections)[number]
  sort?: (typeof ledgerTransactionSorts)[number]
}

// A change that removes every filter and keeps the order.
export const clearedTransactionFilter: Record<Exclude<keyof LedgerTransactionFilter, "sort">, undefined> = {
  q: undefined,
  categoryId: undefined,
  uncategorized: undefined,
  reviewStatus: undefined,
  dateFrom: undefined,
  dateTo: undefined,
  minAmount: undefined,
  maxAmount: undefined,
  direction: undefined,
}

export function hasTransactionFilter(filter: LedgerTransactionFilter): boolean {
  return Object.entries(filter).some(([name, value]) => name in clearedTransactionFilter && value !== undefined)
}

function oneOf<T extends string>(value: unknown, allowed: readonly T[]): T | undefined {
  return allowed.find((option) => option === value)
}

// parseTransactionFilter keeps the usable filters of the URL search params.
export function parseTransactionFilter(search: Record<string, unknown>): LedgerTransactionFilter {
  // the router reads ?q=2026 as a number
  const q = typeof search.q === "string" || typeof search.q === "number" ? String(search.q).trim() : ""
  const id = typeof search.categoryId === "string" ? search.categoryId : ""
  const uncategorized = search.uncategorized === true
  const date = (value: unknown) => (typeof value === "string" && isISODate(value) ? value : undefined)
  const amount = (value: unknown) => (typeof value === "number" && Number.isSafeInteger(value) && value > 0 ? value : undefined)
  const sort = oneOf(search.sort, ledgerTransactionSorts)
  return {
    q: q || undefined,
    categoryId: uncategorized ? undefined : id || undefined,
    uncategorized: uncategorized || undefined,
    reviewStatus: oneOf<LedgerReviewStatus>(search.reviewStatus, ["needsReview", "confirmed"]),
    dateFrom: date(search.dateFrom),
    dateTo: date(search.dateTo),
    minAmount: amount(search.minAmount),
    maxAmount: amount(search.maxAmount),
    direction: oneOf(search.direction, ledgerTransactionDirections),
    sort: sort === "date" ? undefined : sort,
  }
}

// applicableTransactionFilter is the filter of the search params without a
// category that no longer exists, so a deleted one left in the URL does not
// empty the list. categories is undefined until they are loaded.
export function applicableTransactionFilter(search: LedgerTransactionFilter, categories: LedgerCategory[] | undefined): LedgerTransactionFilter {
  const filter = parseTransactionFilter({ ...search })
  const gone = categories !== undefined && !categories.some((category) => category.id === filter.categoryId)
  return gone ? { ...filter, categoryId: undefined } : filter
}

export interface AllTransactionsSearch extends LedgerTransactionFilter {
  // the selected account IDs; absent = all accounts
  accounts?: string[]
  // 1-based page; absent = the first
  page?: number
}

export function parseAllTransactionsSearch(search: Record<string, unknown>): AllTransactionsSearch {
  const raw = Array.isArray(search.accounts) ? search.accounts : []
  const accounts = [...new Set(raw.filter((id): id is string => typeof id === "string" && id !== ""))]
  return {
    ...parseTransactionFilter(search),
    accounts: accounts.length > 0 ? accounts : undefined,
    page: parsePageParam(search.page),
  }
}

// selectedAccountIds keeps the selected IDs that name a known account, so a
// deleted account left in the URL does not empty the list.
export function selectedAccountIds(selected: readonly string[] | undefined, knownIds: readonly string[]): string[] {
  if (!selected) return []
  const known = new Set(knownIds)
  return selected.filter((id) => known.has(id))
}

export function toggleAccount(selected: readonly string[], id: string): string[] {
  return selected.includes(id) ? selected.filter((other) => other !== id) : [...selected, id]
}
