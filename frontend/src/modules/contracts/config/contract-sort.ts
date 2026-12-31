import type { SortValue, TableSort } from "@/lib/table-sort"
import type { BillingInterval, Contract } from "@/modules/contracts/types"

const intervalMonths: Record<BillingInterval, number> = { monthly: 1, quarterly: 3, yearly: 12 }

// What each sortable column of the contracts table is ordered by.
export const contractSortValues: Record<string, (contract: Contract) => SortValue> = {
  name: (c) => c.name,
  productName: (c) => c.productName,
  company: (c) => c.company,
  price: (c) => (c.price === undefined ? undefined : c.price / (intervalMonths[c.billingInterval] ?? 1)),
  startDate: (c) => c.startDate,
  // An expired contract shows "Expired" instead of its date.
  cancellationDate: (c) => (c.expired ? undefined : c.cancellationDate),
}

export const contractSortKeys = Object.keys(contractSortValues)

export const contractDefaultSort: TableSort = { key: "name", direction: "asc" }
