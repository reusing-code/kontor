import path from "path"
import { defineConfig, searchForWorkspaceRoot } from "vite"
import react from "@vitejs/plugin-react"
import tailwindcss from "@tailwindcss/vite"

// The item import specs live at the repo root, outside the dev server's
// allow list; the dialogs embed them with ?raw. Vite checks a ?raw import
// with and without the query, so both are allowed, and nothing else of the
// repo root.
const importSpecs = ["contract-import-spec.txt", "purchase-import-spec.txt", "cost-import-spec.txt"].flatMap((name) => {
  const file = path.resolve(import.meta.dirname, "..", name)
  return [file, `${file}?raw`]
})

export default defineConfig({
  plugins: [react(), tailwindcss()],
  resolve: {
    alias: {
      "@": path.resolve(import.meta.dirname, "./src"),
    },
  },
  server: {
    fs: {
      allow: [searchForWorkspaceRoot(process.cwd()), ...importSpecs],
    },
    proxy: {
      "/api": "http://localhost:8080",
      "/healthz": "http://localhost:8080",
      "/readyz": "http://localhost:8080",
      "/metrics": "http://localhost:8080",
    },
  },
})
