import { describe, expect, it } from "vitest"
import { listDrafts } from "@/lib/drafts-repository"
import { getCostEntries } from "@/modules/auto/lib/vehicle-repository"
import { getAllContracts, getContractsByCategory } from "@/modules/contracts/lib/contract-repository"
import { getAllPurchases, getPurchasesByCategory } from "@/modules/purchases/lib/purchase-repository"
import { mockApi, pageOf } from "@/test/api-mock"

describe("lists the API pages", () => {
  it.each<[string, () => Promise<{ id: string }[]>, string]>([
    ["getAllContracts", getAllContracts, "/contracts?limit=all"],
    ["getContractsByCategory", () => getContractsByCategory("c1"), "/categories/c1/contracts?limit=all"],
    ["getAllPurchases", getAllPurchases, "/purchases?limit=all"],
    ["getPurchasesByCategory", () => getPurchasesByCategory("c1"), "/categories/c1/purchases?limit=all"],
    ["getCostEntries", () => getCostEntries("v1"), "/vehicles/v1/costs?limit=all"],
    ["listDrafts", () => listDrafts(), "/drafts?status=pending&limit=all"],
  ])("%s asks for the whole list and returns its items", async (_, load, path) => {
    const api = mockApi({ [`GET ${path}`]: pageOf([{ id: "a" }, { id: "b" }]) })

    expect(await load()).toEqual([{ id: "a" }, { id: "b" }])
    expect(api.calls.map((call) => call.path)).toEqual([path])
  })
})
