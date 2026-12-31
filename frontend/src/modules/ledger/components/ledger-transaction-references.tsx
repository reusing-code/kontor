import { useState } from "react"
import { useTranslation } from "react-i18next"
import { toast } from "sonner"
import { useModules } from "@/hooks/use-modules"
import { useAddLedgerTransactionReference, useRemoveLedgerTransactionReference } from "@/modules/ledger/hooks/use-ledger-transactions"
import { useTransactionLinker } from "@/modules/ledger/hooks/use-transaction-linker"
import { referenceModuleId, type ReferenceType } from "@/modules/ledger/lib/module-links"
import type { LedgerEmailOrder, LedgerTransaction, LedgerTransactionReference } from "@/modules/ledger/types"
import { LedgerTransactionCreateSection } from "@/modules/ledger/components/ledger-transaction-create-section"
import { LedgerTransactionReferencePicker } from "@/modules/ledger/components/ledger-transaction-reference-picker"
import { ReferenceRow } from "@/modules/ledger/components/ledger-transaction-reference-rows"
import { DeleteConfirmDialog } from "@/components/delete-confirm-dialog"

const referenceTypes: ReferenceType[] = ["purchase", "contract", "vehicle", "cost"]
const undoDuration = 8000

const referenceKey = (reference: LedgerTransactionReference) => `${reference.type}:${reference.targetId}`

// The references of a transaction; adding and removing one saves right away.
export function LedgerTransactionReferences({ transaction, orders }: { transaction: LedgerTransaction; orders: LedgerEmailOrder[] }) {
  const { t } = useTranslation()
  const { isEnabled } = useModules()
  const addReference = useAddLedgerTransactionReference()
  const removeReference = useRemoveLedgerTransactionReference()
  const link = useTransactionLinker(transaction.id)
  const [removing, setRemoving] = useState<string[]>([])
  const [confirming, setConfirming] = useState<LedgerTransactionReference | null>(null)

  const references = transaction.references ?? []
  const availableTypes = referenceTypes.filter((type) => isEnabled(referenceModuleId({ type, targetId: "" })))
  const canCreate = transaction.specialCategory !== "internalTransfer"

  // mutateAsync, because the callbacks of mutate only run for the latest call
  // and several rows can be removed in a row. Errors are shown by the global
  // mutation toast.
  async function add(reference: LedgerTransactionReference): Promise<boolean> {
    try {
      await addReference.mutateAsync({ id: transaction.id, reference })
      toast.success(t("ledger.referenceAdded"))
      return true
    } catch {
      return false
    }
  }

  async function remove(reference: LedgerTransactionReference, canUndo: boolean) {
    const key = referenceKey(reference)
    setRemoving((keys) => [...keys, key])
    try {
      await removeReference.mutateAsync({ id: transaction.id, reference })
      toast.success(t("ledger.referenceRemoved"), canUndo
        ? { duration: undoDuration, action: { label: t("common.undo"), onClick: () => void add(reference) } }
        : undefined)
    } catch {
      // the row stays
    } finally {
      setRemoving((keys) => keys.filter((item) => item !== key))
    }
  }

  // The API adds no reference to a disabled module, so there is no Undo for
  // it and the user is asked first.
  function handleRemove(reference: LedgerTransactionReference) {
    if (isEnabled(referenceModuleId(reference))) {
      void remove(reference, true)
    } else {
      setConfirming(reference)
    }
  }

  return (
    <div className="space-y-3">
      <div className="text-sm font-medium">{t("ledger.crossReferences")}</div>
      <LedgerTransactionReferencePicker availableTypes={availableTypes} onAdd={add} />
      {availableTypes.length > 0 && canCreate && (
        <LedgerTransactionCreateSection transaction={transaction} orders={orders} link={link} />
      )}

      <div className="space-y-2">
        {references.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("ledger.noReferences")}</p>
        ) : (
          references.map((reference) => (
            <ReferenceRow
              key={referenceKey(reference)}
              reference={reference}
              enabled={isEnabled(referenceModuleId(reference))}
              removing={removing.includes(referenceKey(reference))}
              onRemove={() => handleRemove(reference)}
            />
          ))
        )}
      </div>

      <DeleteConfirmDialog
        open={confirming !== null}
        onOpenChange={(open) => { if (!open) setConfirming(null) }}
        description={t("ledger.removeDisabledReferenceConfirm")}
        onConfirm={() => (confirming ? remove(confirming, false) : undefined)}
      />
    </div>
  )
}
