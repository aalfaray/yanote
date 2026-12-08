import { execFileSync } from 'node:child_process';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');

/** Builds the dev binary of the Go app the tests launch (the page itself comes from Vite). */
export default function globalSetup(): void {
  // The binary embeds dist/: build the page once if it was never built
  if (!fs.existsSync(path.join(ROOT, 'dist', 'index.html'))) {
    execFileSync('npm', ['run', 'build'], { cwd: ROOT, stdio: 'inherit', shell: true });
  }
  execFileSync('go', ['build', '-tags', 'dev', '-o', path.join('build', 'bin', 'yanote-e2e.exe'), '.'], { cwd: ROOT, stdio: 'inherit' });
}
