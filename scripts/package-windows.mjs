#!/usr/bin/env node
/**
 * Builds the Windows release of the Go (Wails) app:
 *   dist-go/yanote-Setup-<v>.exe     per-user installer (no admin), bundles Codex
 *   dist-go/yanote-Portable-<v>.exe  single exe (Codex from PATH)
 *   dist-go/latest.yml               lets installed 1.x (Electron) copies auto-update to this one
 *
 * Usage: node scripts/package-windows.mjs [--skip-frontend] [--no-codex]
 * Needs: Go, the Wails CLI (go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.1), NSIS
 * (makensis on PATH, MAKENSIS env, or electron-builder's cached copy).
 */
import { execFileSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
const args = new Set(process.argv.slice(2));
const pkg = JSON.parse(fs.readFileSync(path.join(root, 'package.json'), 'utf8'));
const version = pkg.version;
const out = path.join(root, 'dist-go');
const stage = path.join(out, 'stage');

function run(cmd, cmdArgs, opts = {}) {
  console.log(`> ${cmd} ${cmdArgs.join(' ')}`);
  execFileSync(cmd, cmdArgs, { cwd: root, stdio: 'inherit', shell: process.platform === 'win32' && !path.isAbsolute(cmd), ...opts });
}

function findWails() {
  const home = path.join(os.homedir(), 'go', 'bin', 'wails.exe');
  return fs.existsSync(home) ? home : 'wails';
}

function findMakensis() {
  if (process.env.MAKENSIS && fs.existsSync(process.env.MAKENSIS)) return process.env.MAKENSIS;
  for (const dir of (process.env.PATH || '').split(path.delimiter)) {
    const c = path.join(dir, 'makensis.exe');
    if (fs.existsSync(c)) return c;
  }
  for (const c of ['C:\\Program Files (x86)\\NSIS\\makensis.exe', 'C:\\Program Files\\NSIS\\makensis.exe']) if (fs.existsSync(c)) return c;
  // electron-builder's cached NSIS: Cache/nsis-3.x/nsis-3.x-<id>/Bin/makensis.exe
  const cache = path.join(process.env.LOCALAPPDATA || '', 'electron-builder', 'Cache');
  if (fs.existsSync(cache)) {
    for (const v of fs.readdirSync(cache).filter((d) => /^nsis-\d/.test(d))) {
      const dir = path.join(cache, v);
      for (const sub of [dir, ...fs.readdirSync(dir).map((s) => path.join(dir, s))]) {
        const c = path.join(sub, 'Bin', 'makensis.exe');
        if (fs.existsSync(c)) return c;
      }
    }
  }
  throw new Error('makensis not found: install NSIS or set MAKENSIS');
}

function codexVendor() {
  const dir = path.join(root, 'node_modules', '@openai', 'codex-win32-x64', 'vendor', 'x86_64-pc-windows-msvc');
  return fs.existsSync(path.join(dir, 'bin', 'codex.exe')) ? dir : null;
}

// Keep the exe's version resource in step with package.json
const wailsJsonPath = path.join(root, 'wails.json');
const wailsJson = JSON.parse(fs.readFileSync(wailsJsonPath, 'utf8'));
if (wailsJson.info.productVersion !== version) {
  wailsJson.info.productVersion = version;
  fs.writeFileSync(wailsJsonPath, `${JSON.stringify(wailsJson, null, 2)}\n`);
}

if (!args.has('--skip-frontend')) run('npm', ['run', 'build']);
run(findWails(), ['build', '-s', '-m', '-trimpath', '-ldflags', '-X main.buildMode=production', '-o', 'yanote.exe']);

fs.rmSync(out, { recursive: true, force: true });
fs.mkdirSync(stage, { recursive: true });
fs.copyFileSync(path.join(root, 'build', 'bin', 'yanote.exe'), path.join(stage, 'yanote.exe'));
fs.copyFileSync(path.join(root, 'build', 'windows', 'icon.ico'), path.join(stage, 'icon.ico'));
const vendor = args.has('--no-codex') ? null : codexVendor();
if (vendor) fs.cpSync(vendor, path.join(stage, 'codex'), { recursive: true });
else console.warn('! Codex not bundled: the installed app will use codex from PATH');

const setupName = `yanote-Setup-${version}.exe`;
const setup = path.join(out, setupName);
run(findMakensis(), [
  '-V2', '-INPUTCHARSET', 'UTF8', `-DVERSION=${version}`, `-DSTAGE=${stage}`, `-DOUTFILE=${setup}`, ...(vendor ? ['-DWITH_CODEX'] : []),
  path.join(root, 'build', 'installer', 'yanote.nsi'),
]);
fs.copyFileSync(path.join(stage, 'yanote.exe'), path.join(out, `yanote-Portable-${version}.exe`));

// electron-updater's feed: installed Electron copies download and run this installer silently
const bytes = fs.readFileSync(setup);
const sha512 = createHash('sha512').update(bytes).digest('base64');
fs.writeFileSync(
  path.join(out, 'latest.yml'),
  [
    `version: ${version}`,
    'files:',
    `  - url: ${setupName}`,
    `    sha512: ${sha512}`,
    `    size: ${bytes.length}`,
    `path: ${setupName}`,
    `sha512: ${sha512}`,
    `releaseDate: '${new Date().toISOString()}'`,
    '',
  ].join('\n')
);
fs.rmSync(stage, { recursive: true, force: true });
console.log(`\nDone: ${out}`);
for (const f of fs.readdirSync(out)) console.log(`  ${f}  ${(fs.statSync(path.join(out, f)).size / 1048576).toFixed(1)} MB`);
