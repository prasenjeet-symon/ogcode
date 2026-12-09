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
        replacement: fileURLToPath(new URL('./src/verify/composer-history-session-mock.ts', import.meta.url)),
      },
      {
        find: /^\.\.\/context\/server$/,
        replacement: fileURLToPath(new URL('./src/verify/composer-history-server-mock.ts', import.meta.url)),
      },
    ],
  },
  server: { port: 5202, strictPort: true },
});
