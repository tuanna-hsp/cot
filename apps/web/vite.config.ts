import { defineConfig } from "vite";
import react from "@vitejs/plugin-react";
import tailwindcss from "@tailwindcss/vite";

// `npm run dev` proxies the API to a local twinboxd web listener. twinboxd
// identifies callers by the uid owning the connecting socket, so the dev
// server acts as whoever runs it.
const target = process.env.TWINBOX_URL ?? "http://127.0.0.1:7780";

export default defineConfig({
  plugins: [react(), tailwindcss()],
  build: {
    outDir: "../../internal/web/dist",
    emptyOutDir: true,
    chunkSizeWarningLimit: 1500,
  },
  server: {
    proxy: {
      "/api": {
        target,
        changeOrigin: true,
        ws: true,
        configure: (proxy) => {
          proxy.on("proxyReq", (req) => req.setHeader("origin", target));
          proxy.on("proxyReqWs", (req) => req.setHeader("origin", target));
        },
      },
      "/ui-config.json": { target, changeOrigin: true },
    },
  },
});
