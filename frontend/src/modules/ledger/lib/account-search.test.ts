import { describe, expect, it } from "vitest"
import { parseLedgerAccountSearch } from "@/modules/ledger/lib/account-search"

describe("parseLedgerAccountSearch", () => {
  it("keeps a page after the first and nothing else", () => {
    expect(parseLedgerAccountSearch({ page: 3, other: "x" })).toEqual({ page: 3 })
    expect(parseLedgerAccountSearch({ page: 1 })).toEqual({})
    expect(parseLedgerAccountSearch({ page: "abc" })).toEqual({})
  })

  it("keeps the filters next to the page, but no account selection", () => {
    expect(parseLedgerAccountSearch({ q: "rent", sort: "amount", page: 2, accounts: ["a"] })).toEqual({ q: "rent", sort: "amount", page: 2 })
  })
})
