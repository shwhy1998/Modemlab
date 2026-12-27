import {defineConfig} from "vite"
import react from "@vitejs/plugin-react"
import tailwind from "@tailwindcss/vite"
export default defineConfig({
  plugins: [react(), tailwind()],
  resolve: { alias: { "@": import.meta.dirname + "/src" } },
  server: { proxy: { "/api": "http://127.0.0.1:18169" } },
  build: { outDir: "../web/dist", emptyOutDir: true },
})
