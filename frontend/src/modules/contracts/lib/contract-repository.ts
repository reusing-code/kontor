import type { Contract, ContractFormData } from "@/modules/contracts/types"
import type { Summary } from "@/modules/contracts/types"
import { del, get, getAll, post, postForm, put } from "@/lib/api"
import { itemImportForm, type ItemImportResult } from "@/lib/item-import"

export async function getAllContracts(): Promise<Contract[]> {
  return getAll<Contract>("/contracts")
}

export async function getContractsByCategory(categoryId: string): Promise<Contract[]> {
  return getAll<Contract>(`/categories/${categoryId}/contracts`)
}

export async function getContractById(id: string): Promise<Contract> {
  return get<Contract>(`/contracts/${id}`)
}

export async function createContract(categoryId: string, data: ContractFormData): Promise<Contract> {
  return post<Contract>(`/categories/${categoryId}/contracts`, data)
}

export async function updateContract(id: string, data: ContractFormData): Promise<Contract> {
  return put<Contract>(`/contracts/${id}`, data)
}

export async function moveContract(id: string, categoryId: string): Promise<Contract> {
  return put<Contract>(`/contracts/${id}/category`, { categoryId })
}

export async function deleteContract(id: string): Promise<void> {
  return del(`/contracts/${id}`)
}

export async function getUpcomingRenewals(days: number = 365): Promise<Contract[]> {
  return get<Contract[]>(`/contracts/upcoming-renewals?days=${days}`)
}

export async function getSummary(): Promise<Summary> {
  return get<Summary>("/contracts/summary")
}

export async function importContracts(file: File): Promise<ItemImportResult> {
  return postForm<ItemImportResult>("/contracts/import", itemImportForm(file))
}
