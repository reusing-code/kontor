import type { QueryClient } from "@tanstack/react-query"
import { ledgerKeys } from "@/modules/ledger/keys"

// A changed match word also categorizes open transactions of any account, so
// everything that shows categorized transactions is refreshed.
export function invalidateCategorization(qc: QueryClient) {
  return Promise.all(
    [
      ledgerKeys.categories(),
      ledgerKeys.review(),
      ledgerKeys.transactions(),
      ledgerKeys.accounts(),
      ledgerKeys.transactionList(),
      ledgerKeys.analysis(),
    ].map((queryKey) => qc.invalidateQueries({ queryKey })),
  )
}
