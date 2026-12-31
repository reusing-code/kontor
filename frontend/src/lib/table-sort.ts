export type SortDirection = "asc" | "desc"

export interface TableSort {
  key: string
  direction: SortDirection
}

export type SortValue = string | number | null | undefined

// What a table shows, kept in the URL: `?sort=<column>&dir=desc&q=<text>`.
// Everything at its default is left out.
export interface TableSearch {
  sort?: string
  // only with sort; absent = ascending
  dir?: "desc"
  q?: string
}

function isEmpty(value: SortValue): value is null | undefined | "" {
  return value === undefined || value === null || value === ""
}

function compareValues(a: string | number, b: string | number): number {
  if (typeof a === "number" && typeof b === "number") return a - b
  return String(a).localeCompare(String(b), undefined, { sensitivity: "base" })
}

// sortRows returns the rows ordered by valueOf. Empty values come last in both
// directions, and rows with equal values keep their order.
export function sortRows<T>(rows: readonly T[], valueOf: (row: T) => SortValue, direction: SortDirection): T[] {
  const sign = direction === "asc" ? 1 : -1
  return [...rows].sort((left, right) => {
    const a = valueOf(left)
    const b = valueOf(right)
    if (isEmpty(a) || isEmpty(b)) return Number(isEmpty(a)) - Number(isEmpty(b))
    return sign * compareValues(a, b)
  })
}

// nextSort is the sort after a click on a column header: ascending first, then
// the other direction.
export function nextSort(current: TableSort | undefined, key: string): TableSort {
  return { key, direction: current?.key === key && current.direction === "asc" ? "desc" : "asc" }
}

// parseTableSearch reads the search params of a table page; a column the table
// does not sort by is dropped. The router parses `?q=2024` into a number.
export function parseTableSearch(search: Record<string, unknown>, sortKeys: readonly string[]): TableSearch {
  const sort = typeof search.sort === "string" && sortKeys.includes(search.sort) ? search.sort : undefined
  const q = typeof search.q === "string" || typeof search.q === "number" ? String(search.q) : ""
  return {
    ...(sort ? { sort } : {}),
    ...(sort && search.dir === "desc" ? { dir: "desc" as const } : {}),
    ...(q ? { q } : {}),
  }
}

export function sortFromSearch(search: TableSearch, defaultSort?: TableSort): TableSort | undefined {
  return search.sort ? { key: search.sort, direction: search.dir ?? "asc" } : defaultSort
}

export function tableSearch(sort: TableSort | undefined, q: string, defaultSort?: TableSort): TableSearch {
  const isDefault = sort?.key === defaultSort?.key && sort?.direction === defaultSort?.direction
  return {
    ...(sort && !isDefault ? { sort: sort.key } : {}),
    ...(sort && !isDefault && sort.direction === "desc" ? { dir: "desc" as const } : {}),
    ...(q ? { q } : {}),
  }
}
