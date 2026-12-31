import { useTranslation } from "react-i18next"
import { useLedgerAccounts } from "@/modules/ledger/hooks/use-ledger-accounts"
import { useLedgerCategories } from "@/modules/ledger/hooks/use-ledger-categories"
import { useAllLedgerTransactions } from "@/modules/ledger/hooks/use-ledger-transactions"
import {
  applicableTransactionFilter,
  clearedTransactionFilter,
  hasTransactionFilter,
  selectedAccountIds,
  type AllTransactionsSearch,
} from "@/modules/ledger/lib/transaction-filter"
import { LedgerAccountFilter } from "@/modules/ledger/components/ledger-account-filter"
import { LedgerTransactionFilterBar } from "@/modules/ledger/components/ledger-transaction-filter-bar"
import { LedgerTransactionsTable } from "@/modules/ledger/components/ledger-transactions-table"
import { LedgerTransactionPages, ledgerTransactionPageSize } from "@/modules/ledger/components/ledger-transaction-pages"

interface LedgerAllTransactionsProps {
  // selection, filters and page from the URL
  search: AllTransactionsSearch
  // merges the change into the search and starts again at the first page
  onSearchChange: (change: AllTransactionsSearch) => void
  onPageChange: (page: number, options?: { replace?: boolean }) => void
}

export function LedgerAllTransactions({ search, onSearchChange, onPageChange }: LedgerAllTransactionsProps) {
  const { t } = useTranslation()
  const { data: accounts, isSuccess: accountsLoaded } = useLedgerAccounts()
  const { data: categories } = useLedgerCategories()
  const page = search.page ?? 1
  const selected = selectedAccountIds(search.accounts, (accounts ?? []).map((account) => account.id))
  const filter = applicableTransactionFilter(search, categories)
  const filtered = hasTransactionFilter(filter)
  const query = useAllLedgerTransactions(selected, filter, (page - 1) * ledgerTransactionPageSize, accountsLoaded)

  return (
    <LedgerTransactionPages
      data={query.data}
      isPending={query.isPending}
      isPlaceholderData={query.isPlaceholderData}
      page={page}
      onPageChange={onPageChange}
      toolbar={
        <>
          <LedgerAccountFilter accounts={accounts ?? []} selected={selected} onChange={(ids) => onSearchChange({ accounts: ids })} />
          <LedgerTransactionFilterBar
            filter={filter}
            categories={categories ?? []}
            onChange={onSearchChange}
            onClear={filtered || selected.length > 0 ? () => onSearchChange({ ...clearedTransactionFilter, accounts: undefined }) : undefined}
          />
        </>
      }
    >
      <LedgerTransactionsTable
        transactions={query.data?.items ?? []}
        categories={categories}
        accounts={accounts ?? []}
        emptyText={filtered ? t("ledger.transactionFilter.empty") : undefined}
      />
    </LedgerTransactionPages>
  )
}
