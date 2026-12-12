import { describe, expect, it } from "vitest"
import { screen, waitFor } from "@testing-library/react"
import { EmailSettingsCard } from "@/components/settings/email-settings-card"
import { AuthProvider } from "@/hooks/use-auth"
import { USER_KEY, getToken, setToken } from "@/lib/api"
import { apiError, mockApi } from "@/test/api-mock"
import { renderWithProviders } from "@/test/render"
import { errorToasts } from "@/test/toasts"

const user = { id: "u1", email: "old@example.com", createdAt: "2026-01-01T00:00:00Z" }

function setup(response: unknown) {
  localStorage.setItem(USER_KEY, JSON.stringify(user))
  setToken("session-token")
  const api = mockApi({ "PUT /settings/email": response })
  return {
    api,
    ...renderWithProviders(
      <AuthProvider>
        <EmailSettingsCard />
      </AuthProvider>,
    ),
  }
}

describe("EmailSettingsCard", () => {
  it("sends PUT /settings/email and updates the stored user", async () => {
    const { api, user: u } = setup({ ...user, email: "new@example.com" })
    expect(screen.getByText(/Your account uses old@example\.com/)).toBeInTheDocument()

    await u.type(screen.getByLabelText("New Email"), "New@Example.com")
    await u.type(screen.getByLabelText("Current Password"), "password123")
    await u.click(screen.getByRole("button", { name: "Change Email" }))

    expect(await screen.findByText("Email address changed.")).toBeInTheDocument()
    expect(api.callsTo("PUT", "/settings/email").map((c) => c.body)).toEqual([
      { currentPassword: "password123", newEmail: "New@Example.com" },
    ])
    expect(JSON.parse(localStorage.getItem(USER_KEY) ?? "null")).toEqual({ ...user, email: "new@example.com" })
    expect(screen.getByText(/Your account uses new@example\.com/)).toBeInTheDocument()
    expect(screen.getByLabelText("New Email")).toHaveValue("")
    expect(getToken()).toBe("session-token")
  })

  it("keeps the stored user and the input when the change fails", async () => {
    const { user: u } = setup(apiError(409, "email already registered"))

    await u.type(screen.getByLabelText("New Email"), "taken@example.com")
    await u.type(screen.getByLabelText("Current Password"), "password123")
    await u.click(screen.getByRole("button", { name: "Change Email" }))

    await waitFor(() => expect(errorToasts()).toEqual(["email already registered"]))
    expect(JSON.parse(localStorage.getItem(USER_KEY) ?? "null")).toEqual(user)
    expect(screen.getByLabelText("New Email")).toHaveValue("taken@example.com")
  })
})
