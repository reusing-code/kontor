import { useTranslation } from "react-i18next"
import { useLedgerTransactions } from "@/modules/ledger/hooks/use-ledger-transactions"
import type { LedgerAccountSearch } from "@/modules/ledger/lib/account-search"
import { applicableTransactionFilter, clearedTransactionFilter, hasTransactionFilter, type LedgerTransactionFilter } from "@/modules/ledger/lib/transaction-filter"
import { LedgerTransactionFilterBar } from "@/modules/ledger/components/ledger-transaction-filter-bar"
import { LedgerTransactionsTable } from "@/modules/ledger/components/ledger-transactions-table"
import { LedgerTransactionPages, ledgerTransactionPageSize } from "@/modules/ledger/components/ledger-transaction-pages"
import type { LedgerCategory } from "@/modules/ledger/types"

interface LedgerAccountTransactionsProps {
  accountId: string
  // undefined until they are loaded
  categories: LedgerCategory[] | undefined
  currency?: string
  // filters and page from the URL
  search: LedgerAccountSearch
  // merges the change into the search and starts again at the first page
  onFilterChange: (change: LedgerTransactionFilter) => void
  onPageChange: (page: number, options?: { replace?: boolean }) => void
}

export function LedgerAccountTransactions({ accountId, categories, currency, search, onFilterChange, onPageChange }: LedgerAccountTransactionsProps) {
  const { t } = useTranslation()
  const page = search.page ?? 1
  const filter = applicableTransactionFilter(search, categories)
  const filtered = hasTransactionFilter(filter)
  const query = useLedgerTransactions(accountId, filter, ledgerTransactionPageSize, (page - 1) * ledgerTransactionPageSize)

  return (
    <LedgerTransactionPages
      data={query.data}
      isPending={query.isPending}
      isPlaceholderData={query.isPlaceholderData}
      page={page}
      onPageChange={onPageChange}
      toolbar={
        <LedgerTransactionFilterBar
          filter={filter}
          categories={categories ?? []}
          onChange={onFilterChange}
          onClear={filtered ? () => onFilterChange(clearedTransactionFilter) : undefined}
        />
      }
    >
      <LedgerTransactionsTable
        transactions={query.data?.items ?? []}
        categories={categories}
        pageBalance={query.data?.pageBalance}
        currency={currency}
        emptyText={filtered ? t("ledger.transactionFilter.empty") : undefined}
      />
    </LedgerTransactionPages>
  )
}
