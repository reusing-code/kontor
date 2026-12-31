import { useEffect, useState } from "react"
import { useQueryClient } from "@tanstack/react-query"
import { getRouteApi, useRouter } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { usePageTitle } from "@/hooks/use-page-title"
import { pageError } from "@/lib/query-error"
import { QueryError } from "@/components/query-error"
import { ledgerKeys } from "@/modules/ledger/keys"
import { useLedgerTransaction } from "@/modules/ledger/hooks/use-ledger-transactions"
import { LedgerTransactionDelete } from "@/modules/ledger/components/ledger-transaction-delete"
import { LedgerTransactionDetailsCard } from "@/modules/ledger/components/ledger-transaction-details-card"
import { PaperlessDocumentsSection } from "@/components/paperless/paperless-documents-section"
import type { LedgerTransaction } from "@/modules/ledger/types"

const routeApi = getRouteApi("/ledger/transactions/$transactionId")

export function LedgerTransactionPage() {
  const { t } = useTranslation()
  const router = useRouter()
  const qc = useQueryClient()
  const { transactionId } = routeApi.useParams()
  const [deletedId, setDeletedId] = useState<string>()
  const deleted = deletedId === transactionId
  const transactionQuery = useLedgerTransaction(deleted ? "" : transactionId)
  const { data: transaction } = transactionQuery

  usePageTitle(t("ledger.transaction"), t("app.title"))

  // once nothing on the page reads the deleted transaction any more
  useEffect(() => {
    if (deletedId) qc.removeQueries({ queryKey: ledgerKeys.transaction(deletedId) })
  }, [deletedId, qc])

  // back to the list with its page and filters, or to the account's list when
  // the transaction was opened directly
  function leave({ id, accountId }: LedgerTransaction) {
    setDeletedId(id)
    if (router.history.canGoBack()) router.history.back()
    else void router.navigate({ to: "/ledger/accounts/$accountId", params: { accountId }, replace: true })
  }

  const error = pageError(transactionQuery)
  if (error) {
    return <QueryError error={error} onRetry={() => void transactionQuery.refetch()} />
  }

  if (!transaction) {
    return <div className="text-sm text-muted-foreground">{t("common.loading")}</div>
  }

  return (
    <div className="space-y-6">
      <div className="flex justify-end">
        <LedgerTransactionDelete transaction={transaction} onDeleted={() => leave(transaction)} />
      </div>
      <LedgerTransactionDetailsCard key={transaction.id} transaction={transaction} />
      <PaperlessDocumentsSection
        entityType="transaction"
        entityId={transaction.id}
        entityUrl={`${window.location.origin}/ledger/transactions/${transaction.id}`}
      />
    </div>
  )
}
