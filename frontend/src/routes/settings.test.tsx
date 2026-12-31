import { describe, expect, it } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { SettingsPage } from "@/routes/settings"
import { AuthProvider } from "@/hooks/use-auth"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import { errorToasts } from "@/test/toasts"

const backup = { format: "kontor-export", formatVersion: 2, modules: { contracts: { schemaVersion: 1, categories: [], contracts: [] } } }

function exportFile(content: unknown = backup, name = "kontor-export.json"): File {
  return new File([typeof content === "string" ? content : JSON.stringify(content)], name, { type: "application/json" })
}

// The settings the page shows change once an import succeeded, as after a
// real restore.
function setup({ warnings = [], restoreError, wipe = null }: { warnings?: string[]; restoreError?: unknown; wipe?: unknown } = {}) {
  let renewalDays = 30
  const changeSettings = () => {
    renewalDays = 45
    return { restored: { contracts: 0 }, warnings }
  }
  const api = mockApi({
    "GET /settings": () => ({ renewalDays, reminderFrequency: "weekly", enabledModules: ["contracts", "auto"] }),
    "GET /capabilities": { llm: false, llmVision: false, bankImport: false },
    "GET /paperless/config": { configured: false },
    "GET /tokens": [],
    "POST /import": restoreError ?? changeSettings,
    "POST /modules/contracts/import": changeSettings,
    "POST /modules/auto/import": changeSettings,
    "DELETE /modules/contracts/data": wipe,
    "DELETE /modules/ledger/data": wipe,
  })
  return { api, ...renderWithProviders(<AuthProvider><SettingsPage /></AuthProvider>) }
}

async function renewalDaysInput() {
  const input = await screen.findByLabelText("Renewal timeframe (days)")
  await waitFor(() => expect(input).toHaveValue(30))
  return input
}

describe("SettingsPage restore", () => {
  it("asks before a restore and sends nothing on cancel", async () => {
    const { api, user } = setup()
    await renewalDaysInput()

    await user.upload(screen.getByLabelText("Restore from export"), exportFile())
    const dialog = await screen.findByRole("alertdialog")
    expect(within(dialog).getByText(/Restore from "kontor-export.json"\? Your settings and the categories/)).toBeInTheDocument()
    await user.click(within(dialog).getByRole("button", { name: "Cancel" }))

    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())
    expect(api.calls.filter((c) => c.method === "POST")).toHaveLength(0)
  })

  it("uploads the file after confirming and shows the refetched data", async () => {
    const { api, user } = setup({ warnings: ["paperless links were not imported"] })
    const input = await renewalDaysInput()
    expect(api.callsTo("GET", "/settings")).toHaveLength(1)

    await user.upload(screen.getByLabelText("Restore from export"), exportFile())
    await user.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Restore" }))

    expect(await screen.findByText("Data restored successfully.")).toBeInTheDocument()
    expect(screen.getByText("paperless links were not imported")).toBeInTheDocument()
    expect(api.callsTo("POST", "/import").map((c) => c.body)).toEqual([backup])
    await waitFor(() => expect(input).toHaveValue(45))
    expect(api.callsTo("GET", "/settings")).toHaveLength(2)
    expect(errorToasts()).toEqual([])
  })

  it("shows one error toast when the restore fails", async () => {
    const { api, user } = setup({ restoreError: apiError(409, "import requires the contracts module to have no data") })
    const input = await renewalDaysInput()

    await user.upload(screen.getByLabelText("Restore from export"), exportFile())
    await user.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Restore" }))

    await waitFor(() => expect(errorToasts()).toEqual(["import requires the contracts module to have no data"]))
    expect(api.callsTo("POST", "/import")).toHaveLength(1)
    expect(screen.queryByText("Data restored successfully.")).not.toBeInTheDocument()
    expect(input).toHaveValue(30)
    expect(screen.getByRole("button", { name: "Restore from export" })).toBeEnabled()
  })

  it("says that a failed restore changed nothing", async () => {
    const { user } = setup({ restoreError: apiError(500, "the import failed; nothing was changed", "import_failed") })
    await renewalDaysInput()

    await user.upload(screen.getByLabelText("Restore from export"), exportFile())
    await user.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Restore" }))

    await waitFor(() => expect(errorToasts()).toEqual(["The import failed. Nothing was changed."]))
  })

  it("sends nothing and shows one error toast for a file that is no JSON", async () => {
    const { api, user } = setup()
    await renewalDaysInput()

    await user.upload(screen.getByLabelText("Restore from export"), exportFile("not json"))
    await user.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Restore" }))

    await waitFor(() => expect(errorToasts()).toHaveLength(1))
    expect(api.calls.filter((c) => c.method === "POST")).toHaveLength(0)
  })
})

describe("SettingsPage module import", () => {
  it("asks before importing a module with categories and refetches afterwards", async () => {
    const { api, user } = setup()
    const input = await renewalDaysInput()

    await user.upload(screen.getByLabelText("Export file for Contracts"), exportFile(backup, "contracts.json"))
    const dialog = await screen.findByRole("alertdialog")
    expect(within(dialog).getByText(/Import Contracts data from "contracts.json"\? The categories of Contracts/)).toBeInTheDocument()
    expect(api.calls.filter((c) => c.method === "POST")).toHaveLength(0)
    await user.click(within(dialog).getByRole("button", { name: "Import" }))

    expect(await screen.findByText("Contracts data imported.")).toBeInTheDocument()
    expect(api.callsTo("POST", "/modules/contracts/import").map((c) => c.body)).toEqual([backup])
    await waitFor(() => expect(input).toHaveValue(45))
    expect(api.callsTo("GET", "/settings")).toHaveLength(2)
  })

  it("imports the auto module without asking, since nothing is replaced", async () => {
    const { api, user } = setup()
    await renewalDaysInput()

    await user.upload(screen.getByLabelText("Export file for Auto"), exportFile())

    expect(await screen.findByText("Auto data imported.")).toBeInTheDocument()
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument()
    expect(api.callsTo("POST", "/modules/auto/import")).toHaveLength(1)
    await waitFor(() => expect(api.callsTo("GET", "/settings")).toHaveLength(2))
  })
})

describe("SettingsPage delete all data of a module", () => {
  async function openDialog(user: ReturnType<typeof setup>["user"], module: string) {
    await user.click(await screen.findByRole("button", { name: `Delete all data in ${module}` }))
    return within(await screen.findByRole("alertdialog"))
  }

  it("needs the typed module name, then deletes and refetches", async () => {
    const { api, user } = setup()
    await renewalDaysInput()

    let dialog = await openDialog(user, "Contracts")
    expect(dialog.getByText(/^Delete everything in Contracts\?/)).toBeInTheDocument()
    const confirm = () => dialog.getByRole("button", { name: "Delete all data" })
    expect(confirm()).toBeDisabled()
    await user.type(dialog.getByLabelText('Type "Contracts" to confirm'), "contract")
    expect(confirm()).toBeDisabled()

    // the text does not survive a cancel
    await user.clear(dialog.getByLabelText('Type "Contracts" to confirm'))
    await user.type(dialog.getByLabelText('Type "Contracts" to confirm'), "Contracts")
    expect(confirm()).toBeEnabled()
    await user.click(dialog.getByRole("button", { name: "Cancel" }))
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())
    expect(api.calls.filter((c) => c.method === "DELETE")).toHaveLength(0)
    dialog = await openDialog(user, "Contracts")
    expect(confirm()).toBeDisabled()

    await user.type(dialog.getByLabelText('Type "Contracts" to confirm'), "Contracts")
    await user.click(confirm())
    expect(await screen.findByText("All data in Contracts deleted.")).toBeInTheDocument()
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())
    expect(api.callsTo("DELETE", "/modules/contracts/data")).toHaveLength(1)
    await waitFor(() => expect(api.callsTo("GET", "/settings")).toHaveLength(2))
  })

  it("offers a disabled module without the import and explains a connected bank", async () => {
    const { user } = setup({ wipe: apiError(409, "disconnect the bank connections before deleting the ledger data", "bank_connected") })
    await renewalDaysInput()
    expect(screen.queryByLabelText("Export file for Ledger")).not.toBeInTheDocument()

    const dialog = await openDialog(user, "Ledger")
    await user.type(dialog.getByLabelText('Type "Ledger" to confirm'), "Ledger")
    await user.click(dialog.getByRole("button", { name: "Delete all data" }))

    await waitFor(() => expect(errorToasts()).toEqual(["A bank is still connected. Disconnect it on the bank connections page, then delete the data."]))
    expect(screen.getByRole("alertdialog")).toBeInTheDocument()
  })
})
