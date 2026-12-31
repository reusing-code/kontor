import { useCallback } from "react"
import { getRouteApi, useNavigate } from "@tanstack/react-router"
import { useTranslation } from "react-i18next"
import { usePageTitle } from "@/hooks/use-page-title"
import { LedgerAllTransactions } from "@/modules/ledger/components/ledger-all-transactions"
import { parseAllTransactionsSearch, type AllTransactionsSearch } from "@/modules/ledger/lib/transaction-filter"

const routeApi = getRouteApi("/ledger/transactions")

export function LedgerAllTransactionsPage() {
  const { t } = useTranslation()
  const navigate = useNavigate({ from: "/ledger/transactions" })
  const search = routeApi.useSearch()

  usePageTitle(t("ledger.allTransactions.title"), t("app.title"))

  const changePage = useCallback(
    (next: number, options?: { replace?: boolean }) =>
      void navigate({ search: (prev: AllTransactionsSearch) => parseAllTransactionsSearch({ ...prev, page: next }), replace: options?.replace }),
    [navigate],
  )

  // another selection or filter starts again at the first page
  const changeSearch = (change: AllTransactionsSearch) =>
    void navigate({ search: (prev: AllTransactionsSearch) => parseAllTransactionsSearch({ ...prev, ...change, page: undefined }), replace: true })

  return (
    <div className="space-y-6">
      <div>
        <h1 className="text-2xl font-bold">{t("ledger.allTransactions.title")}</h1>
        <p className="text-sm text-muted-foreground">{t("ledger.allTransactions.description")}</p>
      </div>
      <LedgerAllTransactions search={search} onSearchChange={changeSearch} onPageChange={changePage} />
    </div>
  )
}
