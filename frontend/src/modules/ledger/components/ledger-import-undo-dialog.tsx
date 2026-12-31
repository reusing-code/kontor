import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"
import { useLedgerImportDeleteSummary, useUndoLedgerImport } from "@/modules/ledger/hooks/use-ledger-imports"
import type { LedgerImportBatch } from "@/modules/ledger/types"

interface LedgerImportUndoDialogProps {
  batch: LedgerImportBatch
  accountName: string
  open: boolean
  onOpenChange: (open: boolean) => void
}

// Lists what the undo deletes before it asks; the counts are loaded when the
// dialog opens.
export function LedgerImportUndoDialog({ batch, accountName, open, onOpenChange }: LedgerImportUndoDialogProps) {
  const { t } = useTranslation()
  const { data: summary, isFetching, error } = useLedgerImportDeleteSummary(batch.id, open)
  const undoImport = useUndoLedgerImport()

  const count = (key: string, n: number) => (n > 0 ? [t(key, { count: n })] : [])
  const lines = summary
    ? [
        t("ledger.accountDelete.transactions", { count: summary.transactions }),
        ...count("ledger.importUndo.reviewed", summary.reviewed),
        ...count("ledger.importUndo.split", summary.split),
        ...count("ledger.accountDelete.references", summary.references),
        ...count("ledger.accountDelete.transfers", summary.transfers),
        ...count("ledger.accountDelete.emailOrders", summary.emailOrders),
      ]
    : []

  async function handleUndo() {
    await undoImport.mutateAsync(batch.id)
    toast.success(t("ledger.importUndo.done"))
  }

  return (
    <DeleteConfirmDialog
      open={open}
      onOpenChange={onOpenChange}
      description={t("ledger.importUndo.description", { file: batch.filename, account: accountName })}
      onConfirm={handleUndo}
      actionLabel={t("ledger.importUndo.button")}
      confirmDisabled={!summary || isFetching}
    >
      {error ? (
        <p role="alert" className="text-sm text-destructive">{error.message}</p>
      ) : summary ? (
        <ul className="list-disc space-y-1 pl-5 text-sm">
          {lines.map((line) => (
            <li key={line}>{line}</li>
          ))}
        </ul>
      ) : (
        <p className="text-sm text-muted-foreground">{t("common.loading")}</p>
      )}
      <p className="text-sm text-muted-foreground">{t("ledger.importUndo.afterwards")}</p>
    </DeleteConfirmDialog>
  )
}
