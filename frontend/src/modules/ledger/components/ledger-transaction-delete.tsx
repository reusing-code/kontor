import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { Trash2 } from "lucide-react"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"
import { Button } from "@/components/ui/button"
import { formatDate, formatMinor } from "@/lib/format"
import { useDeleteLedgerTransaction } from "@/modules/ledger/hooks/use-ledger-transactions"
import type { LedgerTransaction } from "@/modules/ledger/types"

interface LedgerTransactionDeleteProps {
  transaction: LedgerTransaction
  onDeleted: () => void
}

export function LedgerTransactionDelete({ transaction, onDeleted }: LedgerTransactionDeleteProps) {
  const { t } = useTranslation()
  const deleteTransaction = useDeleteLedgerTransaction()
  const [confirming, setConfirming] = useState(false)

  const references = transaction.references?.length ?? 0
  const emailOrders = transaction.emailOrderIds?.length ?? 0
  const consequences = [
    ...(references > 0 ? [t("ledger.transactionDelete.references", { count: references })] : []),
    ...(transaction.transferPairTransactionId ? [t("ledger.transactionDelete.transfer")] : []),
    ...(emailOrders > 0 ? [t("ledger.transactionDelete.emailOrders", { count: emailOrders })] : []),
  ]

  async function handleDelete() {
    await deleteTransaction.mutateAsync(transaction.id)
    toast.success(t("ledger.transactionDelete.done"))
    onDeleted()
  }

  return (
    <>
      <Button type="button" variant="outline" onClick={() => setConfirming(true)}>
        <Trash2 className="mr-2 h-4 w-4" />
        {t("ledger.transactionDelete.button")}
      </Button>
      <DeleteConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        description={t("ledger.transactionDelete.description", {
          name: transaction.counterpartyName || t("ledger.transactionDelete.unnamed"),
          date: formatDate(transaction.bookingDate),
          amount: formatMinor(transaction.amountMinor, transaction.currency),
        })}
        onConfirm={handleDelete}
        actionLabel={t("ledger.transactionDelete.button")}
      >
        {consequences.length > 0 && (
          <ul className="list-disc space-y-1 pl-5 text-sm">
            {consequences.map((line) => (
              <li key={line}>{line}</li>
            ))}
          </ul>
        )}
      </DeleteConfirmDialog>
    </>
  )
}
