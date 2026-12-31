import { describe, expect, it } from "vitest"
import { nextSort, parseTableSearch, sortFromSearch, sortRows, tableSearch, type SortValue } from "@/lib/table-sort"
import { contractSortValues } from "@/modules/contracts/config/contract-sort"
import type { Contract } from "@/modules/contracts/types"

const sorted = (values: SortValue[], direction: "asc" | "desc") =>
  sortRows(values.map((value) => ({ value })), (row) => row.value, direction).map((row) => row.value)

const contract = (id: string, fields: Partial<Contract>): Contract => ({
  id, categoryId: "cat", name: id, billingInterval: "monthly", startDate: "2026-01-01",
  minimumDurationMonths: 0, extensionDurationMonths: 0, noticePeriodMonths: 0, createdAt: "", updatedAt: "", ...fields,
})
const byPrice = (contracts: Contract[], direction: "asc" | "desc") =>
  sortRows(contracts, contractSortValues.price, direction).map((c) => c.id)

describe("sortRows", () => {
  it("sorts umlauts and case together", () => {
    expect(sorted(["Zug", "Österreich", "apfel", "Ofen", "Äpfel", "Orange"], "asc")).toEqual([
      "apfel", "Äpfel", "Ofen", "Orange", "Österreich", "Zug",
    ])
  })

  it("puts empty values last in both directions", () => {
    const values = ["b", undefined, "a", "", "c"]
    expect(sorted(values, "asc")).toEqual(["a", "b", "c", undefined, ""])
    expect(sorted(values, "desc")).toEqual(["c", "b", "a", undefined, ""])
  })

  it("sorts numbers by value and does not take 0 for empty", () => {
    expect(sorted([100, undefined, 0, 20], "asc")).toEqual([0, 20, 100, undefined])
    expect(sorted([100, undefined, 0, 20], "desc")).toEqual([100, 20, 0, undefined])
  })

  it("keeps the order of equal rows and the input untouched", () => {
    const rows = [{ id: 1, name: "B" }, { id: 2, name: "a" }, { id: 3, name: "b" }]
    expect(sortRows(rows, (r) => r.name, "desc").map((r) => r.id)).toEqual([1, 3, 2])
    expect(rows.map((r) => r.id)).toEqual([1, 2, 3])
  })
})

describe("contract sort values", () => {
  it("compares prices by their monthly equivalent", () => {
    const contracts = [
      contract("monthly 15", { price: 15 }),
      contract("yearly 120", { price: 120, billingInterval: "yearly" }),
      contract("no price", {}),
      contract("quarterly 36", { price: 36, billingInterval: "quarterly" }),
    ]
    expect(byPrice(contracts, "asc")).toEqual(["yearly 120", "quarterly 36", "monthly 15", "no price"])
    expect(byPrice(contracts, "desc")).toEqual(["monthly 15", "quarterly 36", "yearly 120", "no price"])
  })

  it("treats the hidden date of an expired contract as empty", () => {
    const contracts = [
      contract("expired", { expired: true, cancellationDate: "2020-01-01" }),
      contract("running", { cancellationDate: "2027-01-01" }),
    ]
    expect(sortRows(contracts, contractSortValues.cancellationDate, "asc").map((c) => c.id)).toEqual(["running", "expired"])
  })
})

describe("nextSort", () => {
  it("starts ascending and toggles on the same column", () => {
    expect(nextSort(undefined, "name")).toEqual({ key: "name", direction: "asc" })
    expect(nextSort({ key: "name", direction: "asc" }, "name")).toEqual({ key: "name", direction: "desc" })
    expect(nextSort({ key: "name", direction: "desc" }, "name")).toEqual({ key: "name", direction: "asc" })
    expect(nextSort({ key: "price", direction: "asc" }, "name")).toEqual({ key: "name", direction: "asc" })
  })
})

describe("table search params", () => {
  const defaultSort = { key: "name", direction: "asc" } as const

  it("drops unknown columns, directions and other values", () => {
    expect(parseTableSearch({ sort: "price", dir: "desc", q: "tel", page: 2 }, ["name", "price"])).toEqual({ sort: "price", dir: "desc", q: "tel" })
    expect(parseTableSearch({ sort: "toString", dir: "desc" }, ["name"])).toEqual({})
    expect(parseTableSearch({ sort: "name", dir: "up", q: ["x"] }, ["name"])).toEqual({ sort: "name" })
    expect(parseTableSearch({ q: 2024 }, [])).toEqual({ q: "2024" })
  })

  it("leaves the default sort and an empty filter out", () => {
    expect(tableSearch(defaultSort, "", defaultSort)).toEqual({})
    expect(tableSearch({ key: "name", direction: "desc" }, "x", defaultSort)).toEqual({ sort: "name", dir: "desc", q: "x" })
    expect(tableSearch({ key: "price", direction: "asc" }, "", defaultSort)).toEqual({ sort: "price" })
    expect(tableSearch({ key: "name", direction: "asc" }, "")).toEqual({ sort: "name" })
  })

  it("reads the sort back", () => {
    expect(sortFromSearch({}, defaultSort)).toEqual(defaultSort)
    expect(sortFromSearch({})).toBeUndefined()
    expect(sortFromSearch({ sort: "price", dir: "desc" }, defaultSort)).toEqual({ key: "price", direction: "desc" })
    expect(sortFromSearch({ sort: "price" }, defaultSort)).toEqual({ key: "price", direction: "asc" })
  })
})
