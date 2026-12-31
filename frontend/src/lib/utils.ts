import { clsx, type ClassValue } from "clsx"
import { twMerge } from "tailwind-merge"
import { differenceInDays } from "date-fns"
import { z } from "zod/v4"
import type { Contract } from "@/modules/contracts/types"

export const numericString = (schema: z.ZodNumber) =>
  z.preprocess((v) => (v === "" || v === undefined ? undefined : Number(v)), schema.optional())

export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs))
}

// Money out is red, money in green, in both themes.
export function amountColorClass(amount: number): string {
  return amount < 0 ? "text-destructive" : "text-emerald-600 dark:text-emerald-400"
}

export function getRenewalRowClass(c: Contract): string | undefined {
  if (!c.cancellationDate) return undefined
  const days = differenceInDays(new Date(c.cancellationDate), new Date())
  if (days <= 30) return "bg-destructive/10 hover:bg-destructive/20"
  if (days <= 90) return "bg-yellow-500/10 hover:bg-yellow-500/20"
  return "text-muted-foreground opacity-75"
}
