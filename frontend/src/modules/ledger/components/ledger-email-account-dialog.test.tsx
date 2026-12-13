import { describe, expect, it, vi } from "vitest"
import { screen, waitFor, within } from "@testing-library/react"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import { LedgerEmailAccountDialog } from "@/modules/ledger/components/ledger-email-account-dialog"
import { visibleFolders } from "@/modules/ledger/lib/email-folders"
import type { LedgerEmailAccount } from "@/modules/ledger/types"

const foldersRoute = "POST /ledger/email-accounts/folders"
const folders = ["INBOX", "[Gmail]/Entwürfe", "archive", "Orders"]

const account = {
  id: "7d0a1f6e-6a59-4b3a-9c0b-0d5c8f0f3a11",
  name: "Mail",
  imapHost: "imap.example.com",
  imapPort: 993,
  username: "me@example.com",
  security: "tls",
  folder: "Orders",
  scanSince: "2026-01-01",
} as LedgerEmailAccount

function renderDialog(routes: Record<string, unknown>, existing?: LedgerEmailAccount) {
  const api = mockApi({ "GET /capabilities": { llm: false, llmVision: false, bankImport: false }, ...routes })
  const onSubmit = vi.fn()
  const view = renderWithProviders(
    <LedgerEmailAccountDialog open onOpenChange={() => {}} account={existing} onSubmit={onSubmit} />,
  )
  return { ...view, api, onSubmit }
}

const folderInput = () => screen.getByPlaceholderText<HTMLInputElement>("INBOX")
const folderList = () => screen.getByRole("list", { name: "Folder / label" })
const listed = () => within(folderList()).getAllByRole("button").map((b) => b.textContent)

describe("visibleFolders", () => {
  it("shows everything for an empty field or a listed name, otherwise filters", () => {
    expect(visibleFolders(folders, "  ")).toEqual(folders)
    expect(visibleFolders(folders, "inbox")).toEqual(folders)
    expect(visibleFolders(folders, "gmail")).toEqual(["[Gmail]/Entwürfe"])
    expect(visibleFolders(folders, "R")).toEqual(["[Gmail]/Entwürfe", "archive", "Orders"])
    expect(visibleFolders(folders, "nope")).toEqual([])
  })
})

describe("LedgerEmailAccountDialog folder list", () => {
  it("loads the folders with the stored password of an edited account and fills the input on click", async () => {
    const { user, api } = renderDialog({ [foldersRoute]: { folders } }, account)
    expect(screen.queryByRole("list", { name: "Folder / label" })).not.toBeInTheDocument()

    await user.click(screen.getByRole("button", { name: "Load folders" }))
    await waitFor(() => expect(listed()).toEqual(folders))
    expect(api.callsTo("POST", "/ledger/email-accounts/folders")[0].body).toEqual({
      accountId: account.id,
      imapHost: "imap.example.com",
      imapPort: 993,
      username: "me@example.com",
      security: "tls",
    })
    expect(within(folderList()).getByRole("button", { name: "Orders" })).toHaveAttribute("aria-pressed", "true")

    await user.click(within(folderList()).getByRole("button", { name: "[Gmail]/Entwürfe" }))
    expect(folderInput()).toHaveValue("[Gmail]/Entwürfe")
    expect(listed()).toEqual(folders)
  })

  it("sends the entered password for a new account and filters by what is typed", async () => {
    const { user, api } = renderDialog({ [foldersRoute]: { folders } })
    const dialog = screen.getByRole("dialog")
    await user.type(within(dialog).getByLabelText("Username"), "me@example.com")
    await user.type(within(dialog).getByLabelText("Password"), "s3cret")
    await user.click(screen.getByRole("button", { name: "Load folders" }))
    await waitFor(() => expect(listed()).toEqual(folders))
    expect(api.callsTo("POST", "/ledger/email-accounts/folders")[0].body).toEqual({
      imapHost: "imap.gmail.com",
      imapPort: 0,
      username: "me@example.com",
      password: "s3cret",
      security: "tls",
    })

    await user.clear(folderInput())
    await user.type(folderInput(), "arch")
    expect(listed()).toEqual(["archive"])
    await user.type(folderInput(), "xyz")
    expect(screen.queryByRole("list", { name: "Folder / label" })).not.toBeInTheDocument()
    expect(screen.getByText(/No folder matches/)).toBeInTheDocument()
  })

  it.each([
    ["imap_login_failed", /refused the login/],
    ["imap_login_disabled", /does not allow a login on this connection/],
    ["imap_starttls_unavailable", /does not offer STARTTLS/],
    ["imap_unavailable", /could not be loaded from the mail server/],
    ["password_missing", /Enter the password to load the folders/],
    [undefined, /could not be loaded\. Enter the folder name by hand/],
  ])("keeps the free-text input usable when listing fails (%s)", async (code, message) => {
    const { user, onSubmit } = renderDialog({ [foldersRoute]: apiError(502, "upstream text", code) }, account)
    await user.click(screen.getByRole("button", { name: "Load folders" }))
    expect(await screen.findByRole("alert")).toHaveTextContent(message)
    expect(screen.queryByText(/upstream text/)).not.toBeInTheDocument()

    await user.clear(folderInput())
    await user.type(folderInput(), "Typed/By Hand")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ folder: "Typed/By Hand" })
    expect(onSubmit.mock.calls[0][0]).not.toHaveProperty("password")
  })

  it("needs a password for a new account and keeps the stored one when editing", async () => {
    const { user, onSubmit } = renderDialog({})
    const dialog = screen.getByRole("dialog")
    await user.type(within(dialog).getByLabelText("Account label"), "Mail")
    await user.type(within(dialog).getByLabelText("Username"), "me@example.com")
    await user.click(screen.getByRole("button", { name: "Save" }))
    expect(await screen.findByText("Enter the password.")).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()

    await user.type(within(dialog).getByLabelText("Password"), "s3cret")
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ password: "s3cret", folder: "INBOX" })
  })

  it("says so when the server lists no folders", async () => {
    const { user } = renderDialog({ [foldersRoute]: { folders: [] } }, account)
    await user.click(screen.getByRole("button", { name: "Load folders" }))
    expect(await screen.findByText(/lists no folders/)).toBeInTheDocument()
  })
})

describe("LedgerEmailAccountDialog one folder", () => {
  const withLlm = { "GET /capabilities": { llm: true, llmVision: false, bankImport: false } }

  it("has no Kontor inbox folder, drafts action or pre-classification, also with the LLM", async () => {
    renderDialog(withLlm, account)
    await waitFor(() => expect(screen.getByText(/drafts for the Kontor inbox/)).toBeInTheDocument())
    expect(screen.getAllByRole("radiogroup")).toHaveLength(1)
    expect(screen.queryByRole("switch")).not.toBeInTheDocument()
    expect(screen.queryByText(/Folder for the Kontor inbox/)).not.toBeInTheDocument()
    expect(screen.queryByText(/sender and subject/i, { selector: "label" })).not.toBeInTheDocument()
  })

  it("does not send the removed fields of an account from an older server", async () => {
    const legacy = { ...account, draftsFolder: "Kontor", draftsProcessedAction: "delete", preClassify: true } as LedgerEmailAccount
    const { user, onSubmit } = renderDialog(withLlm, legacy)
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument()
    for (const field of ["draftsFolder", "draftsProcessedAction", "draftsProcessedFolder", "preClassify"]) {
      expect(onSubmit.mock.calls[0][0]).not.toHaveProperty(field)
    }
  })
})

describe("LedgerEmailAccountDialog action for processed emails", () => {
  const orders = () => screen.getByRole("radiogroup", { name: "Processed emails" })
  const save = (user: { click: (el: Element) => Promise<void> }) => user.click(screen.getByRole("button", { name: "Save" }))

  it("keeps emails by default", async () => {
    const { user, onSubmit } = renderDialog({}, account)
    expect(within(orders()).getByRole("radio", { name: "Keep" })).toBeChecked()
    await save(user)
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({
      processedAction: "keep", processedFolder: "",
    })
  })

  it("refuses the scanned folder as the target and takes one from the loaded list", async () => {
    const { user, onSubmit } = renderDialog({ [foldersRoute]: { folders } }, account)
    await user.click(within(orders()).getByRole("radio", { name: "Move" }))
    await save(user)
    expect(await screen.findByText("Choose the folder the emails are moved to.")).toBeInTheDocument()

    const target = screen.getByRole("textbox", { name: "Target folder: Processed emails" })
    await user.type(target, "Orders")
    expect(await screen.findByText("Choose a folder that Kontor does not read.")).toBeInTheDocument()
    expect(onSubmit).not.toHaveBeenCalled()

    await user.click(screen.getByRole("button", { name: "Load folders" }))
    const list = await screen.findByRole("list", { name: "Target folder: Processed emails" })
    await user.clear(target)
    await user.click(within(list).getByRole("button", { name: "archive" }))
    await save(user)
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ processedAction: "move", processedFolder: "archive" })
  })

  it("drops the target folder of another action", async () => {
    const { user, onSubmit } = renderDialog({}, { ...account, processedAction: "move", processedFolder: "Done" })
    expect(screen.getByRole("textbox", { name: "Target folder: Processed emails" })).toHaveValue("Done")
    await user.click(within(orders()).getByRole("radio", { name: "Keep" }))
    await save(user)
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ processedAction: "keep", processedFolder: "" })
  })

  it("asks before an account starts deleting emails", async () => {
    const { user, onSubmit } = renderDialog({}, account)
    await user.click(within(orders()).getByRole("radio", { name: "Delete" }))
    await save(user)
    const confirm = await screen.findByRole("alertdialog")
    expect(confirm).toHaveTextContent(/gone for good/)
    expect(onSubmit).not.toHaveBeenCalled()

    await user.click(within(confirm).getByRole("button", { name: "Cancel" }))
    await waitFor(() => expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument())
    expect(onSubmit).not.toHaveBeenCalled()

    await save(user)
    await user.click(within(await screen.findByRole("alertdialog")).getByRole("button", { name: "Delete processed emails" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalledTimes(1))
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ processedAction: "delete", processedFolder: "" })
  })

  it("does not ask again for an account that already deletes", async () => {
    const { user, onSubmit } = renderDialog({}, { ...account, processedAction: "delete" })
    await save(user)
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(screen.queryByRole("alertdialog")).not.toBeInTheDocument()
  })
})

describe("LedgerEmailAccountDialog security", () => {
  const securitySelect = () => screen.getByRole("combobox", { name: "Encryption" })
  const portInput = () => screen.getByRole<HTMLInputElement>("spinbutton", { name: "IMAP port" })
  const warning = /password and every email go over the network in clear text/

  async function createAccount(user: { type: (el: Element, text: string) => Promise<void> }) {
    const dialog = screen.getByRole("dialog")
    await user.type(within(dialog).getByLabelText("Account label"), "Mail")
    await user.type(within(dialog).getByLabelText("Username"), "me@example.com")
    await user.type(within(dialog).getByLabelText("Password"), "s3cret")
  }

  it("defaults to TLS for a new account and sends the mode", async () => {
    const { user, onSubmit } = renderDialog({})
    expect(securitySelect()).toHaveTextContent("TLS (port 993)")
    expect(portInput()).toHaveValue(null)
    expect(portInput()).toHaveAttribute("placeholder", "993")
    expect(screen.queryByText(warning)).not.toBeInTheDocument()
    await createAccount(user)
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ security: "tls", imapPort: 0 })
    expect(onSubmit.mock.calls[0][0]).not.toHaveProperty("useTls")
  })

  it("sends STARTTLS with its port placeholder and warns only for no encryption", async () => {
    const { user, onSubmit } = renderDialog({})
    await user.click(securitySelect())
    await user.click(await screen.findByRole("option", { name: "STARTTLS (port 143)" }))
    expect(portInput()).toHaveAttribute("placeholder", "143")
    expect(screen.queryByText(warning)).not.toBeInTheDocument()

    await user.click(securitySelect())
    await user.click(await screen.findByRole("option", { name: "None (unencrypted)" }))
    expect(screen.getByRole("alert")).toHaveTextContent(warning)
    expect(portInput()).toHaveAttribute("placeholder", "143")
    await createAccount(user)
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ security: "none" })
  })

  it("preselects the stored mode when editing and keeps it", async () => {
    const { user, onSubmit } = renderDialog({}, { ...account, security: "none", imapPort: 143 })
    expect(securitySelect()).toHaveTextContent("None (unencrypted)")
    expect(portInput()).toHaveValue(143)
    expect(screen.getByRole("alert")).toHaveTextContent(warning)
    await user.click(screen.getByRole("button", { name: "Save" }))
    await waitFor(() => expect(onSubmit).toHaveBeenCalled())
    expect(onSubmit.mock.calls[0][0]).toMatchObject({ security: "none", imapPort: 143 })
  })

  it("lists the folders with the chosen mode", async () => {
    const { user, api } = renderDialog({ [foldersRoute]: { folders } }, { ...account, security: "starttls", imapPort: 143 })
    expect(securitySelect()).toHaveTextContent("STARTTLS (port 143)")
    await user.click(screen.getByRole("button", { name: "Load folders" }))
    await waitFor(() => expect(listed()).toEqual(folders))
    expect(api.callsTo("POST", "/ledger/email-accounts/folders")[0].body).toMatchObject({ security: "starttls", imapPort: 143 })

    await user.click(securitySelect())
    await user.click(await screen.findByRole("option", { name: "TLS (port 993)" }))
    await user.click(screen.getByRole("button", { name: "Load folders" }))
    await waitFor(() => expect(api.callsTo("POST", "/ledger/email-accounts/folders")).toHaveLength(2))
    expect(api.callsTo("POST", "/ledger/email-accounts/folders")[1].body).toMatchObject({ security: "tls" })
  })
})
