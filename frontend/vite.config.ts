import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

export default defineConfig({
  plugins: [react()],
  server: {
    host: "0.0.0.0",
    port: 43128,
    strictPort: true,
    proxy: {
      "/api": { target: "http://127.0.0.1:43127", ws: true }
    }
  },
  build: { outDir: "dist", emptyOutDir: true }
});
