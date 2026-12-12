import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query"
import { setToken } from "@/lib/api"
import { updateSettings, changePassword, changeEmail, importModuleData, restoreBackup } from "@/lib/settings-repository"
import { useAuth } from "@/hooks/use-auth"
import { settingsQueryOptions } from "@/hooks/use-modules"
import { settingsKeys } from "@/lib/query-keys"
import i18n from "@/i18n"
import type { ModuleId } from "@/types/modules"
import type { SettingsUpdate } from "@/types/settings"

export function useSettings() {
  return useQuery(settingsQueryOptions)
}

export function useUpdateSettings() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (data: SettingsUpdate) => updateSettings(data),
    onSuccess: () => qc.invalidateQueries({ queryKey: settingsKeys.all }),
  })
}

export function useChangePassword() {
  return useMutation({
    mutationFn: ({ currentPassword, newPassword }: { currentPassword: string; newPassword: string }) =>
      changePassword(currentPassword, newPassword),
    onSuccess: ({ token }) => setToken(token),
  })
}

export function useChangeEmail() {
  const { updateUser } = useAuth()
  return useMutation({
    mutationFn: ({ currentPassword, newEmail }: { currentPassword: string; newEmail: string }) =>
      changeEmail(currentPassword, newEmail),
    onSuccess: (user) => updateUser(user),
  })
}

const importErrorMeta = { errorMessage: (error: Error) => error.message || i18n.t("settings.restoreFailed") }

// A restore or import changes settings and module data alike, so every query
// is refetched.
export function useRestoreBackup() {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (file: File) => restoreBackup(file),
    onSuccess: () => qc.invalidateQueries(),
    meta: importErrorMeta,
  })
}

export function useImportModule(id: ModuleId) {
  const qc = useQueryClient()
  return useMutation({
    mutationFn: (file: File) => importModuleData(id, file),
    onSuccess: () => qc.invalidateQueries(),
    meta: importErrorMeta,
  })
}
