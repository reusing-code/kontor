import type { ReactNode } from "react"
import { describe, expect, it, vi } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { apiError, mockApi, pageOf } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import type { LedgerCategory, LedgerTransaction, LedgerTransactionReference } from "@/modules/ledger/types"
import { LedgerTransactionDetailsCard } from "@/modules/ledger/components/ledger-transaction-details-card"
import { useLedgerTransaction } from "@/modules/ledger/hooks/use-ledger-transactions"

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

const settings = (enabledModules: string[]) => ({ renewalDays: 30, reminderFrequency: "weekly", enabledModules })

function StoredTransaction() {
  const { data } = useLedgerTransaction("txn-1")
  return data ? <LedgerTransactionDetailsCard transaction={data} /> : null
}

// The card over a stored transaction that the reference calls and the PUT
// change, as the backend does.
function setupStored(initial: LedgerTransaction, routes: Record<string, unknown> = {}) {
  const state = { transaction: initial }
  const setReferences = (update: (references: LedgerTransactionReference[]) => LedgerTransactionReference[]) =>
    (state.transaction = { ...state.transaction, references: update(state.transaction.references ?? []) })
  const removeRoutes = Object.fromEntries((initial.references ?? []).map((ref) => [
    `DELETE /ledger/transactions/txn-1/references/${ref.type}/${ref.targetId}`,
    () => setReferences((refs) => refs.filter((item) => item.targetId !== ref.targetId)),
  ]))
  const api = mockApi({
    "GET /settings": settings(["ledger", "purchases"]),
    "GET /ledger/categories": [category("groceries", "Groceries")],
    "GET /ledger/email-orders": [],
    "GET /ledger/transactions/txn-1/transfer-candidates": { items: [] },
    "GET /paperless/config": { configured: false },
    "GET /purchases?limit=all": pageOf(purchases),
    "GET /modules/purchases/categories": [],
    "GET /ledger/transactions/txn-1": () => state.transaction,
    "PUT /ledger/transactions/txn-1": (call: { body: object }) => (state.transaction = { ...state.transaction, ...call.body }),
    "POST /ledger/transactions/txn-1/references": (call: { body: LedgerTransactionReference }) => setReferences((refs) => [...refs, call.body]),
    ...removeRoutes,
    ...routes,
  })
  return { api, state, ...renderWithProviders(<StoredTransaction />) }
}

const purchase = (id: string, itemName: string) => ({ id, categoryId: "cat", itemName, createdAt: at, updatedAt: at })
const purchases = [purchase("desk", "Desk"), purchase("lamp", "Lamp")]
const linked: LedgerTransaction = { ...txn, references: [{ type: "purchase", targetId: "desk" }, { type: "purchase", targetId: "lamp" }] }

const postPath = "/ledger/transactions/txn-1/references"
// By text and with time to spare: role queries over the whole card are slow,
// and the first render waits for several requests.
const findReference = (name: string) => screen.findByText(name, { selector: "a" }, { timeout: 4000 })
const row = async (name: string) => within((await findReference(name)).parentElement!.parentElement!)

describe("LedgerTransactionDetailsCard references", () => {
  it("removes references one after the other, each with its own Undo", async () => {
    const { api, user } = setupStored(linked)

    const [desk, lamp] = [await row("Desk"), await row("Lamp")]
    await user.click(desk.getByRole("button", { name: "Delete" }))
    await user.click(lamp.getByRole("button", { name: "Delete" }))

    expect(await screen.findByText("No references linked yet.", undefined, { timeout: 4000 })).toBeInTheDocument()
    expect(api.callsTo("DELETE", `${postPath}/purchase/desk`)).toHaveLength(1)
    expect(api.callsTo("DELETE", `${postPath}/purchase/lamp`)).toHaveLength(1)

    await waitFor(() => expect(screen.getAllByText("Undo")).toHaveLength(2))
    for (const undo of screen.getAllByText("Undo")) await user.click(undo)

    expect(await findReference("Desk")).toBeInTheDocument()
    expect(await findReference("Lamp")).toBeInTheDocument()
    expect(api.callsTo("POST", postPath).map((c) => c.body)).toEqual(
      expect.arrayContaining([{ type: "purchase", targetId: "desk" }, { type: "purchase", targetId: "lamp" }]),
    )
    expect(api.callsTo("PUT", "/ledger/transactions/txn-1")).toHaveLength(0)
  })

  it("keeps the row and shows the error when the removal fails", async () => {
    const { user } = setupStored(linked, { [`DELETE ${postPath}/purchase/desk`]: apiError(500, "disk full") })

    const remove = (await row("Desk")).getByRole("button", { name: "Delete" })
    await user.click(remove)

    expect(await screen.findByText("disk full")).toBeInTheDocument()
    expect(screen.getByRole("link", { name: "Desk" })).toBeInTheDocument()
    await waitFor(() => expect(remove).toBeEnabled())
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull()
  })

  it("keeps the chosen target when adding it fails", async () => {
    const { user } = setupStored(txn, { [`POST ${postPath}`]: apiError(500, "disk full") })

    await user.click(await screen.findByRole("combobox", { name: "Select target" }))
    await user.click(await screen.findByRole("option", { name: "Lamp" }))
    await user.click(screen.getByRole("button", { name: "Add reference" }))

    expect(await screen.findByText("disk full")).toBeInTheDocument()
    expect(screen.getByRole("combobox", { name: "Select target" })).toHaveTextContent("Lamp")
    expect(screen.getByText("No references linked yet.")).toBeInTheDocument()
  })

  it("asks before it removes a reference to a disabled module, which has no Undo", async () => {
    const { api, user } = setupStored({ ...txn, references: [{ type: "contract", targetId: "con-1" }] })

    // the hint appears once the settings are loaded
    await screen.findByText("(module disabled)")
    await user.click(screen.getByRole("button", { name: "Delete" }))
    const dialog = within(await screen.findByRole("alertdialog"))
    expect(dialog.getByText(/The module of this entry is disabled/)).toBeInTheDocument()
    expect(api.callsTo("DELETE", `${postPath}/contract/con-1`)).toHaveLength(0)

    await user.click(dialog.getByRole("button", { name: "Delete" }))
    expect(await screen.findByText("Reference removed.")).toBeInTheDocument()
    expect(await screen.findByText("No references linked yet.")).toBeInTheDocument()
    expect(screen.queryByRole("button", { name: "Undo" })).toBeNull()
  })
})

describe("LedgerTransactionDetailsCard note and links", () => {
  const stored: LedgerTransaction = { ...linked, note: "Weekly shopping", links: ["https://example.com/a.pdf"] }

  it("sends only note and links and shows unsaved changes until they are saved", async () => {
    const { api, user } = setupStored(stored)
    const save = await screen.findByRole("button", { name: "Save" })
    expect(save).toBeDisabled()
    expect(screen.queryByText("Unsaved changes")).toBeNull()

    const note = screen.getByRole("textbox", { name: "Note" })
    await user.type(note, " for two")
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument()
    await user.type(screen.getByRole("textbox", { name: "Links" }), "{Enter}https://example.com/b.pdf")
    await user.click(save)

    expect(await screen.findByText("Transaction details saved.")).toBeInTheDocument()
    expect(api.callsTo("PUT", "/ledger/transactions/txn-1").map((c) => c.body)).toEqual([
      { note: "Weekly shopping for two", links: ["https://example.com/a.pdf", "https://example.com/b.pdf"] },
    ])
    await waitFor(() => expect(screen.queryByText("Unsaved changes")).toBeNull())
    expect(save).toBeDisabled()
    expect(note).toHaveValue("Weekly shopping for two")
    expect(screen.getByRole("link", { name: "https://example.com/b.pdf" })).toBeInTheDocument()
    expect(screen.getByRole("link", { name: "Desk" })).toBeInTheDocument()
  })

  it("is not dirty after the text is back to what is stored", async () => {
    const { user } = setupStored(stored)
    const note = await screen.findByRole("textbox", { name: "Note" })

    await user.type(note, "!")
    expect(screen.getByRole("button", { name: "Save" })).toBeEnabled()
    await user.type(note, "{Backspace}")
    expect(screen.getByRole("button", { name: "Save" })).toBeDisabled()
  })

  it("keeps typed text through a reference change, a failed save and typing during a save", async () => {
    const { api, state, user } = setupStored(stored, { "PUT /ledger/transactions/txn-1": apiError(500, "disk full") })
    const note = await screen.findByRole("textbox", { name: "Note" })
    await user.type(note, " 1")

    await user.click((await row("Desk")).getByRole("button", { name: "Delete" }))
    await waitFor(() => expect(screen.queryByRole("link", { name: "Desk" })).toBeNull())
    expect(note).toHaveValue("Weekly shopping 1")

    await user.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("disk full")).toBeInTheDocument()
    expect(note).toHaveValue("Weekly shopping 1")
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument()

    let finish = () => {}
    api.routes["PUT /ledger/transactions/txn-1"] = (call: { body: object }) =>
      new Promise((resolve) => {
        finish = () => resolve((state.transaction = { ...state.transaction, ...call.body }))
      })
    await user.click(screen.getByRole("button", { name: "Save" }))
    await user.type(note, "2")
    finish()
    expect(await screen.findByText("Transaction details saved.")).toBeInTheDocument()
    expect(state.transaction.note).toBe("Weekly shopping 1")
    expect(note).toHaveValue("Weekly shopping 12")
    expect(screen.getByText("Unsaved changes")).toBeInTheDocument()
    await waitFor(() => expect(screen.getByRole("button", { name: "Save" })).toBeEnabled())
  })
})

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

  function setupCosts(enabledModules: string[]) {
    return setupStored(txn, {
      "GET /settings": settings(enabledModules),
      "GET /vehicles": [{ id: "veh-1", name: "Golf", createdAt: at, updatedAt: at }],
      "GET /costs": [cost, { ...cost, id: "c0000000-0000-4000-8000-000000000002", description: "", type: "fuel", date: "2026-09-01" }],
      [`GET /costs/${costId}`]: cost,
    })
  }

  it("offers the cost entries of all vehicles and links the chosen one at once", async () => {
    const { api, user } = setupCosts(["ledger", "auto"])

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
    expect(await screen.findByText("Reference added.")).toBeInTheDocument()
    expect(api.callsTo("POST", "/ledger/transactions/txn-1/references").map((c) => c.body)).toEqual([{ type: "cost", targetId: costId }])
    expect(api.callsTo("PUT", "/ledger/transactions/txn-1")).toHaveLength(0)
  })

  it("offers no cost references while the auto module is disabled", async () => {
    const { api, user } = setupCosts(["ledger", "purchases"])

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
