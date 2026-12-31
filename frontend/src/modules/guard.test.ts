import { afterEach, beforeEach, describe, expect, it } from "vitest"
import { createQueryClient, queryClient } from "@/lib/query-client"
import { moduleGuard } from "@/modules/guard"
import { apiError, mockApi } from "@/test/api-mock"

describe("moduleGuard", () => {
  beforeEach(() => {
    queryClient.clear()
    queryClient.setDefaultOptions(createQueryClient().getDefaultOptions())
  })
  afterEach(() => queryClient.clear())

  it("asks for the settings once and opens the page when they cannot be loaded", async () => {
    const api = mockApi({ "GET /settings": apiError(500, "down") })

    await expect(moduleGuard("ledger")()).resolves.toBeUndefined()
    expect(api.callsTo("GET", "/settings")).toHaveLength(1)
  })
})
