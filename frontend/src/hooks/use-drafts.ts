import { queryOptions, useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import i18n from "@/i18n"
import { ApiError } from "@/lib/api"
import { acceptDraftsBatch, getDraftSummary, listDrafts, rejectDraft, updateDraft } from "@/lib/drafts-repository"
import { useCapabilities } from "@/hooks/use-capabilities"
import { usePaperlessConfig } from "@/hooks/use-paperless"
import { draftKeys } from "@/lib/query-keys"
import type { DraftBatchResult, DraftUpdateInput } from "@/types/drafts"

// Counts of pending and of all drafts; invalidated with every ["drafts"] change.
export const draftSummaryQueryOptions = queryOptions({
  queryKey: draftKeys.summary(),
  queryFn: getDraftSummary,
  refetchInterval: 60 * 1000,
})

// The inbox is available when the paperless pipeline can feed it (the LLM and
// a paperless connection) or when drafts exist, e.g. created by an agent
// through MCP, so they are never hidden.
export function useInboxAvailable() {
  const { llm } = useCapabilities()
  const { data: config } = usePaperlessConfig()
  const { data: summary } = useQuery(draftSummaryQueryOptions)
  return (llm && (config?.configured ?? false)) || (summary?.total ?? 0) > 0
}

export function usePendingDrafts(enabled: boolean) {
  return useQuery({
    queryKey: draftKeys.pending(),
    queryFn: () => listDrafts("pending"),
    enabled,
    refetchInterval: 60 * 1000,
  })
}

export function useUpdateDraft() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, input }: { id: string; input: DraftUpdateInput }) => updateDraft(id, input),
    onSuccess: () => qc.invalidateQueries({ queryKey: draftKeys.all }),
  })
}

// Single accept saves the create dialog's data into the draft and accepts it
// through the batch path with this one ID, so the entity gets the ID derived
// from the draft and a retry never creates a second one. A failed request
// throws (the global mutation toast reports it); a failed draft is a result
// that the caller reports. A draft that is no longer pending (an earlier
// attempt whose answer was lost) is not saved again: the batch then reports
// it as already accepted. Refetches everything like the bulk accept.
export function useAcceptDraft() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: async ({ id, content }: { id: string; content: DraftUpdateInput }): Promise<DraftBatchResult> => {
      try {
        await updateDraft(id, content)
      } catch (err) {
        if (!(err instanceof ApiError && err.status === 409)) throw err
      }
      const { results, error } = await acceptDraftsBatch([id], window.location.origin)
      const result = results.find((r) => r.id === id)
      if (!result) throw error ?? new Error(i18n.t("common.error"))
      return result
    },
    meta: { errorMessage: (e) => i18n.t("drafts.acceptFailed", { message: e.message }) },
    onSettled: () => qc.invalidateQueries(),
  })
}

export function useRejectDraft() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => rejectDraft(id),
    onSettled: () => qc.invalidateQueries({ queryKey: draftKeys.all }),
  })
}

// Bulk accept creates entries of any module on the server, so everything is
// refetched afterwards instead of listing every module's query keys.
export function useAcceptDraftsBatch() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ ids, onProgress }: { ids: string[]; onProgress?: (done: number) => void }) =>
      acceptDraftsBatch(ids, window.location.origin, onProgress),
    onSettled: () => qc.invalidateQueries(),
  })
}
