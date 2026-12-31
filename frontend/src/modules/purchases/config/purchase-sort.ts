import type { SortValue, TableSort } from "@/lib/table-sort"
import type { Purchase } from "@/modules/purchases/types"

// What each sortable column of the purchases table is ordered by.
export const purchaseSortValues: Record<string, (purchase: Purchase) => SortValue> = {
  itemName: (p) => p.itemName,
  type: (p) => p.type,
  brand: (p) => p.brand,
  dealer: (p) => p.dealer,
  price: (p) => p.price,
  purchaseDate: (p) => p.purchaseDate,
}

export const purchaseSortKeys = Object.keys(purchaseSortValues)

export const purchaseDefaultSort: TableSort = { key: "purchaseDate", direction: "desc" }
