import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import i18n from "@/i18n"
import { ApiError } from "@/lib/api"
import { defaultErrorMessage, type KontorMutationMeta } from "@/lib/query-client"
import { draftKeys } from "@/lib/query-keys"
import { invalidateAllExcept } from "@/modules/ledger/hooks/invalidate-all-except"
import { ledgerKeys } from "@/modules/ledger/keys"
import {
  commitLedgerImport,
  getLedgerImportDeleteSummary,
  getLedgerImports,
  previewLedgerImport,
  undoLedgerImport,
} from "@/modules/ledger/lib/ledger-repository"
import type { LedgerCommitRequest, LedgerFileSourceType } from "@/modules/ledger/types"

export function useLedgerImports() {
  return useQuery({
    queryKey: ledgerKeys.imports(),
    queryFn: getLedgerImports,
  })
}

const importErrorMeta: KontorMutationMeta = {
  errorMessage: (e) =>
    e instanceof ApiError && e.code ? i18n.t(`ledger.importErrors.${e.code}`, { defaultValue: e.message }) : defaultErrorMessage(e),
}

export function useLedgerPreviewImport() {
  return useMutation({
    mutationFn: (input: { file: File; sourceType: LedgerFileSourceType; accountId?: string }) => previewLedgerImport(input),
    meta: importErrorMeta,
  })
}

export function useLedgerCommitImport() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ previewId, data }: { previewId: string; data: LedgerCommitRequest }) => commitLedgerImport(previewId, data),
    meta: importErrorMeta,
    // also after a failure: a part of the rows may be stored
    onSettled: () =>
      Promise.all(
        [
          ledgerKeys.accounts(),
          ledgerKeys.imports(),
          ledgerKeys.categories(),
          ledgerKeys.transactionList(),
          ledgerKeys.review(),
          ledgerKeys.suggestionStatus(),
          // the backend runs the recurring-payment detection after a commit
          draftKeys.all,
        ].map((queryKey) => qc.invalidateQueries({ queryKey })),
      ),
  })
}

export function useLedgerImportDeleteSummary(importId: string, enabled: boolean) {
  return useQuery({
    queryKey: ledgerKeys.importDeleteSummary(importId),
    queryFn: () => getLedgerImportDeleteSummary(importId),
    enabled,
    staleTime: 0,
  })
}

// The undo changes balances, the analyses, email orders, transfer partners and
// the items the transactions were linked to; also after a failure, because a
// part of the transactions may be gone.
export function useUndoLedgerImport() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => undoLedgerImport(id),
    meta: importErrorMeta,
    onSettled: (_data, _error, id) => {
      void invalidateAllExcept(qc, ledgerKeys.importDeleteSummary(id))
    },
  })
}
