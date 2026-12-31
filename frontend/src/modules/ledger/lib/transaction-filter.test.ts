import { describe, expect, it } from "vitest"
import { defaultParseSearch, defaultStringifySearch } from "@tanstack/react-router"
import {
  applicableTransactionFilter,
  clearedTransactionFilter,
  hasTransactionFilter,
  parseAllTransactionsSearch,
  parseTransactionFilter,
  selectedAccountIds,
  toggleAccount,
  type AllTransactionsSearch,
} from "@/modules/ledger/lib/transaction-filter"
import type { LedgerCategory } from "@/modules/ledger/types"

describe("parseAllTransactionsSearch", () => {
  it("keeps distinct non-empty string IDs", () => {
    expect(parseAllTransactionsSearch({ accounts: ["a", "b", "a", "", 3] })).toEqual({ accounts: ["a", "b"] })
  })

  it("means all accounts without a usable selection", () => {
    expect(parseAllTransactionsSearch({})).toEqual({})
    expect(parseAllTransactionsSearch({ accounts: [] })).toEqual({})
    expect(parseAllTransactionsSearch({ accounts: "a" })).toEqual({})
  })

  it("keeps a page after the first", () => {
    expect(parseAllTransactionsSearch({ accounts: ["a"], page: 3 })).toEqual({ accounts: ["a"], page: 3 })
    expect(parseAllTransactionsSearch({ page: 1 })).toEqual({})
    expect(parseAllTransactionsSearch({ page: "x" })).toEqual({})
  })
})

const everyFilter: AllTransactionsSearch = {
  accounts: ["a", "b"],
  q: "rent",
  categoryId: "0b0e7a52-6a3f-4d6e-9d0e-0d3c4b1f7a11",
  reviewStatus: "needsReview",
  dateFrom: "2026-03-01",
  dateTo: "2026-03-31",
  minAmount: 1250,
  maxAmount: 100000,
  direction: "out",
  sort: "amount_asc",
  page: 3,
}

describe("the filters in the URL", () => {
  const roundTrip = (search: AllTransactionsSearch) => parseAllTransactionsSearch(defaultParseSearch(defaultStringifySearch(search)))

  it("survive a round trip", () => {
    expect(roundTrip(everyFilter)).toEqual(everyFilter)
    expect(roundTrip({ uncategorized: true })).toEqual({ uncategorized: true })
    for (const q of ["2026", "true", "1e3", "007", "a&b=c", '"x"']) {
      expect(roundTrip({ q })).toEqual({ q })
    }
  })

  it("read text typed into the URL by hand", () => {
    expect(parseAllTransactionsSearch(defaultParseSearch("?q=2026&minAmount=500"))).toEqual({ q: "2026", minAmount: 500 })
  })

  it("leave no trace when there are none", () => {
    expect(defaultStringifySearch(parseAllTransactionsSearch({ sort: "date", q: "  ", page: 1 }))).toBe("")
  })

  it("drop what the API would refuse", () => {
    expect(
      parseTransactionFilter({
        q: { a: 1 }, categoryId: 5, uncategorized: "yes", reviewStatus: "open", dateFrom: "01.03.2026", dateTo: "2026-02-30",
        minAmount: -1, maxAmount: 1.5, direction: "up", sort: "name",
      }),
    ).toEqual({})
  })

  it("ask for uncategorized or a category, not both", () => {
    expect(parseTransactionFilter({ categoryId: "a", uncategorized: true })).toEqual({ uncategorized: true })
  })
})

describe("clearedTransactionFilter", () => {
  it("removes every filter and keeps the order", () => {
    const cleared = parseTransactionFilter({ ...everyFilter, ...clearedTransactionFilter })
    expect(cleared).toEqual({ sort: "amount_asc" })
    expect(hasTransactionFilter(cleared)).toBe(false)
    expect(hasTransactionFilter({ minAmount: 1 })).toBe(true)
  })
})

describe("applicableTransactionFilter", () => {
  it("ignores a category that is gone, once the categories are known", () => {
    const categories = [{ id: "food" }] as LedgerCategory[]
    expect(applicableTransactionFilter({ categoryId: "food", q: "x" }, categories)).toEqual({ categoryId: "food", q: "x" })
    expect(applicableTransactionFilter({ categoryId: "gone", q: "x" }, categories)).toEqual({ q: "x" })
    expect(applicableTransactionFilter({ categoryId: "gone" }, undefined)).toEqual({ categoryId: "gone" })
  })
})

describe("selectedAccountIds", () => {
  it("drops IDs of unknown accounts", () => {
    expect(selectedAccountIds(["a", "gone"], ["a", "b"])).toEqual(["a"])
    expect(selectedAccountIds(undefined, ["a"])).toEqual([])
  })
})

describe("toggleAccount", () => {
  it("adds and removes an account", () => {
    expect(toggleAccount(["a"], "b")).toEqual(["a", "b"])
    expect(toggleAccount(["a", "b"], "a")).toEqual(["b"])
  })
})
