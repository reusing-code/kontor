import type { ReactNode } from "react"
import { describe, expect, it, vi } from "vitest"
import { screen, waitFor } from "@testing-library/react"
import { mockApi, pageOf } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import type { LedgerCategory, LedgerTransaction } from "@/modules/ledger/types"
import { LedgerTransactionDetailsCard } from "@/modules/ledger/components/ledger-transaction-details-card"

vi.mock("@tanstack/react-router", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@tanstack/react-router")>()),
  Link: ({ children, to }: { children: ReactNode; to: string }) => <a href={to}>{children}</a>,
}))

const at = "2026-11-01T10:00:00Z"
const category = (id: string, name: string, parentId?: string): LedgerCategory => ({ id, name, parentId, matchWords: [], createdAt: at, updatedAt: at })

const txn: LedgerTransaction = {
  id: "txn-1",
  accountId: "acc",
  bookingDate: "2026-11-02",
  amountMinor: -17235,
  currency: "EUR",
  counterpartyName: "Marktkauf",
  categoryId: "groceries",
  reviewStatus: "confirmed",
  categorizationSource: "manual",
  sourceType: "dkb.csv",
  importBatchId: "batch",
  fingerprint: "fp",
  createdAt: at,
  updatedAt: at,
}

function setup(transaction: LedgerTransaction) {
  const api = mockApi({
    "GET /settings": { renewalDays: 30, reminderFrequency: "weekly", enabledModules: ["ledger"] },
    "GET /ledger/categories": [category("food", "Food"), category("groceries", "Groceries", "food"), category("cash", "Cash")],
    "GET /ledger/email-orders": [],
    "GET /ledger/transactions/txn-1/transfer-candidates": { items: [] },
    "GET /paperless/config": { configured: false },
    "POST /ledger/transactions/txn-1/review": { transaction: { ...transaction, categoryId: "cash" } },
  })
  return { api, ...renderWithProviders(<LedgerTransactionDetailsCard transaction={transaction} />) }
}

describe("LedgerTransactionDetailsCard category", () => {
  it("changes the category through a review", async () => {
    const { api, user } = setup(txn)

    const select = await screen.findByRole("combobox", { name: "Category" })
    await waitFor(() => expect(select).toHaveTextContent("Food › Groceries"))
    await user.click(select)
    await user.click(screen.getByRole("option", { name: "Cash" }))

    await waitFor(() => expect(api.callsTo("POST", "/ledger/transactions/txn-1/review")).toHaveLength(1))
    expect(api.callsTo("POST", "/ledger/transactions/txn-1/review")[0].body).toEqual({ categoryId: "cash", addMatchWords: [] })
    expect(await screen.findByText("Category changed.")).toBeInTheDocument()
  })

  it("keeps the category of a linked transfer read-only and offers no split", async () => {
    setup({ ...txn, categoryId: undefined, transferPairTransactionId: "00000000-0000-4000-8000-000000000001", specialCategory: "internalTransfer" })

    expect(await screen.findByText("A linked internal transfer cannot be split. Unlink it first.")).toBeInTheDocument()
    expect(screen.queryByRole("combobox", { name: "Category" })).toBeNull()
  })
})

describe("LedgerTransactionDetailsCard cost references", () => {
  const costId = "c0000000-0000-4000-8000-000000000001"
  const cost = { id: costId, vehicleId: "veh-1", type: "service", description: "Inspection", date: "2026-10-30", createdAt: at, updatedAt: at }

  function setupModules(enabledModules: string[]) {
    const api = mockApi({
      "GET /settings": { renewalDays: 30, reminderFrequency: "weekly", enabledModules },
      "GET /ledger/categories": [category("groceries", "Groceries")],
      "GET /ledger/email-orders": [],
      "GET /ledger/transactions/txn-1/transfer-candidates": { items: [] },
      "GET /paperless/config": { configured: false },
      "GET /vehicles": [{ id: "veh-1", name: "Golf", createdAt: at, updatedAt: at }],
      "GET /purchases?limit=all": pageOf([]),
      "GET /costs": [cost, { ...cost, id: "c0000000-0000-4000-8000-000000000002", description: "", type: "fuel", date: "2026-09-01" }],
      [`GET /costs/${costId}`]: cost,
      "PUT /ledger/transactions/txn-1": (call: { body: object }) => ({ ...txn, ...call.body }),
    })
    return { api, ...renderWithProviders(<LedgerTransactionDetailsCard transaction={txn} />) }
  }

  it("offers the cost entries of all vehicles and saves the chosen one as a reference", async () => {
    const { api, user } = setupModules(["ledger", "auto"])

    const typeSelect = await screen.findByRole("combobox", { name: "Reference type" })
    await user.click(typeSelect)
    await user.click(await screen.findByRole("option", { name: "Vehicle cost" }))
    await user.click(screen.getByRole("combobox", { name: "Select target" }))
    const options = await screen.findAllByRole("option")
    expect(options.map((option) => option.textContent)).toEqual([
      expect.stringMatching(/2026 · Inspection · Golf$/),
      expect.stringMatching(/2026 · Fuel · Golf$/),
    ])
    await user.click(options[0])
    await user.click(screen.getByRole("button", { name: "Add reference" }))
    expect(await screen.findByRole("link", { name: "Inspection" })).toHaveAttribute("href", "/auto/vehicles/veh-1")

    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(api.callsTo("PUT", "/ledger/transactions/txn-1")).toHaveLength(1))
    expect(api.callsTo("PUT", "/ledger/transactions/txn-1")[0].body).toMatchObject({ references: [{ type: "cost", targetId: costId }] })
    expect(api.callsTo("POST", "/ledger/transactions/txn-1/references")).toHaveLength(0)
  })

  it("offers no cost references while the auto module is disabled", async () => {
    const { api, user } = setupModules(["ledger", "purchases"])

    const typeSelect = await screen.findByRole("combobox", { name: "Reference type" })
    await user.click(typeSelect)
    expect((await screen.findAllByRole("option")).map((option) => option.textContent)).toEqual(["Purchases"])
    expect(api.callsTo("GET", "/costs")).toHaveLength(0)
  })
})

describe("LedgerTransactionDetailsCard contract references", () => {
  it("labels a linked contract with its name", async () => {
    const contractId = "a0000000-0000-4000-8000-000000000001"
    mockApi({
      "GET /settings": { renewalDays: 30, reminderFrequency: "weekly", enabledModules: ["ledger", "contracts"] },
      "GET /ledger/categories": [category("groceries", "Groceries")],
      "GET /ledger/email-orders": [],
      "GET /ledger/transactions/txn-1/transfer-candidates": { items: [] },
      "GET /paperless/config": { configured: false },
      "GET /contracts?limit=all": pageOf([{ id: contractId, name: "Fiber 500", company: "ACME Telecom", startDate: "2026-01-01" }]),
    })
    renderWithProviders(<LedgerTransactionDetailsCard transaction={{ ...txn, references: [{ type: "contract", targetId: contractId }] }} />)

    expect(await screen.findByRole("link", { name: "Fiber 500" })).toHaveAttribute("href", `/contracts/${contractId}`)
    expect(screen.getByText("ACME Telecom • 2026-01-01")).toBeInTheDocument()
  })
})
