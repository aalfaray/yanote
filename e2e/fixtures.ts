import { test as base, chromium, type Browser, type Page } from '@playwright/test';
import { spawn, execFileSync, type ChildProcess } from 'node:child_process';
import fs from 'node:fs';
import net from 'node:net';
import os from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { E2E_RENDERER_PORT } from '../playwright.config.ts';

const ROOT = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..');
/** Dev build of the Go app (built by e2e/globalSetup.ts) */
export const E2E_EXE = path.join(ROOT, 'build', 'bin', 'yanote-e2e.exe');

/** The running app: close it, or wait until it closes by itself (close / waitForEvent('close')). */
export interface YanoteProcess {
  close: () => Promise<void>;
  waitForEvent: (event: 'close') => Promise<void>;
}

export interface YanoteApp {
  app: YanoteProcess;
  window: Page;
}

function freePort(): Promise<number> {
  return new Promise((resolve, reject) => {
    const srv = net.createServer();
    srv.listen(0, '127.0.0.1', () => {
      const { port } = srv.address() as net.AddressInfo;
      srv.close(() => resolve(port));
    });
    srv.on('error', reject);
  });
}

async function waitForServer(url: string, child: ChildProcess, timeoutMs = 60_000): Promise<void> {
  const start = Date.now();
  while (Date.now() - start < timeoutMs) {
    if (child.exitCode !== null) throw new Error(`yanote exited with code ${child.exitCode}`);
    try {
      const res = await fetch(url);
      if (res.ok) return;
    } catch {
      // not listening yet
    }
    await new Promise((r) => setTimeout(r, 300));
  }
  throw new Error(`yanote did not start at ${url}`);
}

function killTree(child: ChildProcess): void {
  if (child.exitCode !== null || !child.pid) return;
  try {
    execFileSync('taskkill', ['/PID', String(child.pid), '/T', '/F'], { stdio: 'ignore' });
  } catch {
    // already gone
  }
}

/**
 * Starts the real yanote (Go backend) on `dataDir`, a throwaway folder: the user's notes and
 * settings are never touched. Its page is driven from Playwright's Chromium through the Wails
 * dev server; the native window stays hidden and blank (YANOTE_E2E).
 */
export async function launchYanote(dataDir: string): Promise<YanoteApp> {
  const port = await freePort();
  const child = spawn(E2E_EXE, [], {
    cwd: ROOT,
    env: {
      ...process.env,
      YANOTE_USER_DATA: dataDir,
      YANOTE_E2E: '1',
      devserver: `localhost:${port}`,
      frontenddevserverurl: `http://localhost:${E2E_RENDERER_PORT}`,
    },
    stdio: 'ignore',
    windowsHide: true,
  });
  const exited = new Promise<void>((resolve) => child.once('exit', () => resolve()));
  let browser: Browser | null = null;
  try {
    await waitForServer(`http://localhost:${port}/`, child);
    browser = await chromium.launch();
    const window = await browser.newPage({ viewport: { width: 520, height: 680 } });
    await window.goto(`http://localhost:${port}/`);
    await window.waitForFunction(() => Boolean((window as unknown as { yanoteAPI?: unknown }).yanoteAPI));
    const opened = browser;
    const app: YanoteProcess = {
      close: async () => {
        killTree(child);
        await exited;
        await opened.close().catch(() => undefined);
      },
      waitForEvent: async () => {
        await exited;
        await opened.close().catch(() => undefined);
      },
    };
    return { app, window };
  } catch (err) {
    killTree(child);
    await browser?.close().catch(() => undefined);
    throw err;
  }
}

/** Fresh data folder with the UI in Spanish (the texts the tests look for). */
export function createDataDir(): string {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'yanote-e2e-'));
  fs.writeFileSync(path.join(dir, 'app-config.json'), JSON.stringify({ language: 'es' }));
  return dir;
}

type Fixtures = { dataDir: string; yanote: YanoteApp };

export const test = base.extend<Fixtures>({
  // Playwright reads the fixtures a function needs from its first argument, so it must be a pattern
  // oxlint-disable-next-line no-empty-pattern
  dataDir: async ({}, provide) => {
    const dir = createDataDir();
    await provide(dir);
    // WebView2 lets go of its profile folder a moment after the app exits
    try {
      fs.rmSync(dir, { recursive: true, force: true, maxRetries: 20, retryDelay: 250 });
    } catch (err) {
      console.warn(`could not remove ${dir}:`, (err as Error).message);
    }
  },
  yanote: async ({ dataDir }, provide) => {
    const running = await launchYanote(dataDir);
    await provide(running);
    await running.app.close().catch(() => undefined);
  },
});

export { expect } from '@playwright/test';
