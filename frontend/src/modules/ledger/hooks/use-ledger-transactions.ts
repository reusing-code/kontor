import { hashKey, keepPreviousData, useMutation, useQuery, useQueryClient, type QueryClient } from "@tanstack/react-query"
import type { KontorMutationMeta } from "@/lib/query-client"
import { vehicleKeys } from "@/modules/auto/keys"
import { contractKeys } from "@/modules/contracts/keys"
import { ledgerKeys } from "@/modules/ledger/keys"
import { purchaseKeys } from "@/modules/purchases/keys"
import {
  addLedgerTransactionReference,
  deleteLedgerTransaction,
  getAllLedgerTransactions,
  getLedgerTransactionById,
  getLedgerTransactions,
  getLedgerTransferCandidates,
  linkLedgerTransfer,
  removeLedgerTransactionReference,
  setLedgerTransactionSplits,
  unlinkLedgerTransfer,
  updateLedgerTransactionDetails,
} from "@/modules/ledger/lib/ledger-repository"
import type { LedgerTransactionFilter } from "@/modules/ledger/lib/transaction-filter"
import type {
  LedgerTransaction,
  LedgerTransactionDetailsInput,
  LedgerTransactionReference,
  LedgerTransactionSplit,
  LedgerTransferLinkInput,
  LedgerTransferLinkResult,
} from "@/modules/ledger/types"

// The shown page stays on screen while another page or filter of the same
// account loads.
export function useLedgerTransactions(accountId: string, filter: LedgerTransactionFilter, limit: number, offset: number) {
  return useQuery({
    queryKey: ledgerKeys.accountTransactionsPage(accountId, filter, limit, offset),
    queryFn: () => getLedgerTransactions(accountId, filter, limit, offset),
    enabled: accountId !== "",
    placeholderData: (previous, previousQuery) => (previousQuery?.queryKey[2] === accountId ? previous : undefined),
  })
}

// The shown page stays on screen while another page, selection or filter loads.
export function useAllLedgerTransactions(
  accountIds: readonly string[],
  filter: LedgerTransactionFilter,
  offset: number,
  enabled: boolean = true,
  limit: number = 100,
) {
  const sorted = [...accountIds].sort()
  return useQuery({
    queryKey: ledgerKeys.transactionListPage(sorted, filter, limit, offset),
    queryFn: () => getAllLedgerTransactions(sorted, filter, limit, offset),
    enabled,
    placeholderData: keepPreviousData,
  })
}

export function useLedgerTransaction(transactionId: string) {
  return useQuery({
    queryKey: ledgerKeys.transaction(transactionId),
    queryFn: () => getLedgerTransactionById(transactionId),
    enabled: Boolean(transactionId),
  })
}

export function useLedgerTransferCandidates(transactionId: string) {
  return useQuery({
    queryKey: ledgerKeys.transferCandidates(transactionId),
    queryFn: () => getLedgerTransferCandidates(transactionId),
  })
}

function invalidateTransactionDetails(qc: QueryClient, transaction: LedgerTransaction) {
  return Promise.all([
    qc.invalidateQueries({ queryKey: ledgerKeys.transaction(transaction.id) }),
    qc.invalidateQueries({ queryKey: ledgerKeys.transferCandidates(transaction.id) }),
    qc.invalidateQueries({ queryKey: ledgerKeys.accountTransactions(transaction.accountId) }),
    qc.invalidateQueries({ queryKey: ledgerKeys.transactionList() }),
    qc.invalidateQueries({ queryKey: contractKeys.all }),
    qc.invalidateQueries({ queryKey: purchaseKeys.all }),
    qc.invalidateQueries({ queryKey: vehicleKeys.all }),
  ])
}

export function useUpdateLedgerTransactionDetails() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, data }: { id: string; data: LedgerTransactionDetailsInput }) => updateLedgerTransactionDetails(id, data),
    onSuccess: (transaction) => invalidateTransactionDetails(qc, transaction),
  })
}

// Deleting a transaction changes balances, the analyses, email orders, the
// other side of a transfer and the items it was linked to, so every query is
// refreshed, except those of the deleted transaction itself, which the page
// still shows.
export function useDeleteLedgerTransaction() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => deleteLedgerTransaction(id),
    onSuccess: (_, id) => {
      const deleted = hashKey(ledgerKeys.transaction(id))
      void qc.invalidateQueries({
        predicate: ({ queryKey }) => hashKey(queryKey.slice(0, ledgerKeys.transaction(id).length)) !== deleted,
      })
    },
  })
}

export function useSetLedgerTransactionSplits() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, splits }: { id: string; splits: LedgerTransactionSplit[] }) => setLedgerTransactionSplits(id, splits),
    onSuccess: (transaction) =>
      Promise.all([invalidateTransactionDetails(qc, transaction), qc.invalidateQueries({ queryKey: ledgerKeys.review() })]),
  })
}

export function useAddLedgerTransactionReference(meta?: KontorMutationMeta) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, reference }: { id: string; reference: LedgerTransactionReference }) =>
      addLedgerTransactionReference(id, reference),
    meta,
    onSuccess: (transaction) => invalidateTransactionDetails(qc, transaction),
  })
}

export function useRemoveLedgerTransactionReference() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, reference }: { id: string; reference: LedgerTransactionReference }) =>
      removeLedgerTransactionReference(id, reference),
    onSuccess: (transaction) => invalidateTransactionDetails(qc, transaction),
  })
}

function invalidateTransferPair(qc: QueryClient, result: LedgerTransferLinkResult) {
  const transactions = result.pairedTransaction ? [result.transaction, result.pairedTransaction] : [result.transaction]
  return Promise.all(
    transactions.flatMap((txn) => [
      qc.invalidateQueries({ queryKey: ledgerKeys.transaction(txn.id) }),
      qc.invalidateQueries({ queryKey: ledgerKeys.transferCandidates(txn.id) }),
      qc.invalidateQueries({ queryKey: ledgerKeys.accountTransactions(txn.accountId) }),
      qc.invalidateQueries({ queryKey: ledgerKeys.transactionList() }),
    ]),
  )
}

export function useLinkLedgerTransfer() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: ({ id, data }: { id: string; data: LedgerTransferLinkInput }) => linkLedgerTransfer(id, data),
    onSuccess: (result) => invalidateTransferPair(qc, result),
  })
}

export function useUnlinkLedgerTransfer() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (id: string) => unlinkLedgerTransfer(id),
    onSuccess: (result) => invalidateTransferPair(qc, result),
  })
}
