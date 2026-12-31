import { getRouteApi } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { usePageTitle } from "@/hooks/use-page-title"
import { pageError } from "@/lib/query-error"
import { QueryError } from "@/components/query-error"
import { useLedgerTransaction } from "@/modules/ledger/hooks/use-ledger-transactions"
import { LedgerTransactionDetailsCard } from "@/modules/ledger/components/ledger-transaction-details-card"
import { PaperlessDocumentsSection } from "@/components/paperless/paperless-documents-section"

const routeApi = getRouteApi("/ledger/transactions/$transactionId")

export function LedgerTransactionPage() {
  const { t } = useTranslation()
  const { transactionId } = routeApi.useParams()
  const transactionQuery = useLedgerTransaction(transactionId)
  const { data: transaction } = transactionQuery

  usePageTitle(t("ledger.transaction"), t("app.title"))

  const error = pageError(transactionQuery)
  if (error) {
    return <QueryError error={error} onRetry={() => void transactionQuery.refetch()} />
  }

  if (!transaction) {
    return <div className="text-sm text-muted-foreground">{t("common.loading")}</div>
  }

  return (
    <div className="space-y-6">
      <LedgerTransactionDetailsCard key={transaction.id} transaction={transaction} />
      <PaperlessDocumentsSection
        entityType="transaction"
        entityId={transaction.id}
        entityUrl={`${window.location.origin}/ledger/transactions/${transaction.id}`}
      />
    </div>
  )
}
