import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// Assets are embedded in the binary and served from any path, so the base
// must be relative. The dev server proxies the headless backend; the backend
// rejects requests whose Host or Origin does not match its own address, so
// both headers are rewritten to the target.
export default defineConfig({
  base: "./",
  plugins: [react(), tailwindcss()],
  server: {
    proxy: {
      "/api": {
        target: "http://127.0.0.1:7390",
        changeOrigin: true,
        // http-proxy applies these over the original headers, which satisfies
        // the backend's Host/Origin checks in dev.
        headers: { Origin: "http://127.0.0.1:7390" },
      },
    },
  },
  build: {
    target: "es2022",
    sourcemap: false,
  },
});
