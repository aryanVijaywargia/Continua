import { fileURLToPath } from 'node:url';
import react from '@vitejs/plugin-react';
import { defineConfig, type Plugin } from 'vite';

/** Puts the script and the styles into the page, so the design is one file. */
function oneFile(): Plugin {
  return {
    name: 'one-file',
    enforce: 'post',
    generateBundle(_options, bundle) {
      const page = bundle['index.html'];
      if (page?.type !== 'asset') throw new Error('The build made no index.html.');
      let html = String(page.source);
      for (const [name, file] of Object.entries(bundle)) {
        if (file.type === 'chunk') {
          // A function, because "$&" in the code would otherwise mean the matched text.
          const code = file.code.replaceAll('</script', '<\\/script');
          html = html
            .replace(new RegExp(`\\s*<script[^>]*${name}"[^>]*></script>`), '')
            .replace('</body>', () => `<script type="module">${code}</script>\n  </body>`);
          delete bundle[name];
        } else if (name.endsWith('.css')) {
          html = html.replace(
            new RegExp(`<link[^>]*${name}"[^>]*>`),
            () => `<style>${String(file.source)}</style>`
          );
          delete bundle[name];
        }
      }
      page.source = html;
    },
  };
}

export default defineConfig({
  root: fileURLToPath(new URL('.', import.meta.url)),
  mode: 'design',
  plugins: [react(), oneFile()],
  resolve: {
    // The other alphabets of the fonts would make the file four times as large.
    alias: [{ find: /^@fontsource\/(.+)\/(\d+)\.css$/, replacement: '@fontsource/$1/latin-$2.css' }],
  },
  css: { postcss: fileURLToPath(new URL('..', import.meta.url)) },
  build: { assetsInlineLimit: Number.MAX_SAFE_INTEGER, emptyOutDir: true, outDir: 'dist' },
});
