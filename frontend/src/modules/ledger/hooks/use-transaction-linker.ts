import i18n from "@/i18n"
import { useAddLedgerTransactionReference } from "@/modules/ledger/hooks/use-ledger-transactions"
import type { LedgerTransactionReference } from "@/modules/ledger/types"

// Links a newly created entity to the transaction. Resolves to false when the
// link failed; the error toast says that the entry exists all the same.
export type TransactionLinker = (reference: LedgerTransactionReference) => Promise<boolean>

export function useTransactionLinker(transactionId: string): TransactionLinker {
  const addReference = useAddLedgerTransactionReference({
    errorMessage: (e) => i18n.t("ledger.createFromTransaction.linkFailed", { message: e.message }),
  })
  return async (reference) => {
    try {
      await addReference.mutateAsync({ id: transactionId, reference })
      return true
    } catch {
      return false
    }
  }
}
