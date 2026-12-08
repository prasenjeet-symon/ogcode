import { defineConfig } from 'vite';
import solidPlugin from 'vite-plugin-solid';
import tailwindcss from '@tailwindcss/vite';

export default defineConfig({
  plugins: [solidPlugin(), tailwindcss()],
  // `host: true` + allowedHosts: the default (::1 only) makes the page unreachable at
  // 127.0.0.1 and through the preview hostname; this harness is opened by eye.
  server: { host: true, allowedHosts: ['.localhost'], port: 5199, strictPort: true },
});
