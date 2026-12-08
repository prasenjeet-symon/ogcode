import { defineConfig } from 'vite';
import solidPlugin from 'vite-plugin-solid';
import tailwindcss from '@tailwindcss/vite';
import { fileURLToPath } from 'node:url';

export default defineConfig({
  plugins: [solidPlugin(), tailwindcss()],
  resolve: {
    alias: [
      {
        find: /^\.\.\/context\/session$/,
        replacement: fileURLToPath(new URL('./src/verify/turn-usage-session-mock.ts', import.meta.url)),
      },
    ],
  },
  server: { host: true, allowedHosts: ['.localhost'], port: 5199, strictPort: true },
});
