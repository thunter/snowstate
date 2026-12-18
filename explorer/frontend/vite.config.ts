import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";

// base "./" so the app works when SAR serves it under a URL prefix; all API
// calls are relative ("./api/...") for the same reason.
export default defineConfig({
  base: "./",
  plugins: [react()],
  server: {
    proxy: { "/api": "http://127.0.0.1:8080" },
  },
  test: {
    environment: "jsdom",
  },
});
