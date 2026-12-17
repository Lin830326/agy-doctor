import * as esbuild from 'esbuild';
import { mkdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = dirname(fileURLToPath(import.meta.url));
const templatePath = resolve(__dirname, 'template.html');
const outPath = resolve(__dirname, '..', 'internal', 'ui', 'dist', 'dashboard.html');

// 將 TypeScript 與 @modelcontextprotocol/ext-apps 打包成單一 IIFE 字串，內嵌回單檔 HTML
const result = await esbuild.build({
  entryPoints: [resolve(__dirname, 'src', 'app.ts')],
  bundle: true,
  minify: true,
  format: 'esm',
  target: ['es2022'],
  write: false,
});

const bundledJS = result.outputFiles[0].text;
const template = readFileSync(templatePath, 'utf8');
// 使用函式替換避免 bundledJS 中的 $& / $' 等字元被 String.prototype.replace 誤解
const html = template.replace('/* __INLINE_SCRIPT__ */', () => bundledJS);

mkdirSync(dirname(outPath), { recursive: true });
writeFileSync(outPath, html, 'utf8');

console.log(`Built self-contained MCP App HTML: ${outPath} (${(Buffer.byteLength(html) / 1024).toFixed(1)} KiB)`);
