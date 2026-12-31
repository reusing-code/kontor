import type { ReactNode } from "react"
import { ArrowDown, ArrowUp, ChevronsUpDown } from "lucide-react"
import { TableHead } from "@/components/ui/table"
import { nextSort, type TableSort } from "@/lib/table-sort"

export interface TableSorting {
  sort?: TableSort
  onSortChange: (sort: TableSort) => void
}

interface SortableTableHeadProps {
  sortKey: string
  // absent = a plain header
  sorting?: TableSorting
  children: ReactNode
}

export function SortableTableHead({ sortKey, sorting, children }: SortableTableHeadProps) {
  if (!sorting) return <TableHead>{children}</TableHead>

  const direction = sorting.sort?.key === sortKey ? sorting.sort.direction : undefined
  const Icon = direction === "asc" ? ArrowUp : direction === "desc" ? ArrowDown : ChevronsUpDown

  return (
    <TableHead aria-sort={direction === "asc" ? "ascending" : direction === "desc" ? "descending" : "none"}>
      <button
        type="button"
        onClick={() => sorting.onSortChange(nextSort(sorting.sort, sortKey))}
        className="-mx-1 inline-flex items-center gap-1 rounded-sm px-1 hover:underline focus-visible:outline-2"
      >
        {children}
        <Icon className={direction ? "h-3.5 w-3.5" : "h-3.5 w-3.5 text-muted-foreground/60"} aria-hidden="true" />
      </button>
    </TableHead>
  )
}
