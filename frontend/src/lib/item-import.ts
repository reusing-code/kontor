// The response of an item import (contracts, purchases, vehicle costs).
export interface ItemImportResult {
  created: number
  errors: { row: number; error: string }[]
}

export function itemImportForm(file: File): FormData {
  const form = new FormData()
  form.append("file", file)
  return form
}
