import { parsePageParam } from "@/lib/pagination"
import { parseTransactionFilter, type LedgerTransactionFilter } from "@/modules/ledger/lib/transaction-filter"

// Search params of /ledger/accounts/$accountId: the filters and the 1-based
// page of the transaction list, left out for the first page.
export interface LedgerAccountSearch extends LedgerTransactionFilter {
  page?: number
}

export function parseLedgerAccountSearch(search: Record<string, unknown>): LedgerAccountSearch {
  return { ...parseTransactionFilter(search), page: parsePageParam(search.page) }
}
