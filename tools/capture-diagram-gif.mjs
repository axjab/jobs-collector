#!/usr/bin/env node
// Deterministically render an Archify HTML diagram's live CSS animation to GIF.
//
// The page's animations whose duration equals the SVG's --flow-cycle are paused
// and seeked to exact per-frame currentTime values; no wall-clock screenshots.
// Requires Node with global WebSocket, Chrome/Chromium (CHROME) and ffmpeg.
//
// Usage:
//   node tools/capture-diagram-gif.mjs --html docs/daemon-architecture.html \
//     --out docs/architecture.gif --fps 50 --duration 4.8 --theme dark

import { spawn } from 'node:child_process';
import { once } from 'node:events';
import fs from 'node:fs';
import os from 'node:os';
import path from 'node:path';
import { pathToFileURL } from 'node:url';

const DEFAULTS = {
  html: 'docs/daemon-architecture.html',
  out: 'docs/architecture.gif',
  fps: 30,
  duration: 4.8,
  theme: 'dark',
  width: 960,
  viewport: '1128x850',
  chrome: process.env.CHROME || 'chromium',
  ffmpeg: process.env.FFMPEG || 'ffmpeg',
};

function parseArgs(argv) {
  const opts = { ...DEFAULTS };
  for (let i = 0; i < argv.length; i++) {
    const arg = argv[i];
    if (arg === '--help' || arg === '-h') {
      console.log(
        'Usage: node tools/capture-diagram-gif.mjs [--html FILE] [--out FILE] ' +
          '[--fps N] [--duration SECONDS] [--theme dark|light] [--width PX] ' +
          '[--viewport WxH] [--chrome PATH] [--ffmpeg PATH]',
      );
      process.exit(0);
    }
    if (!arg.startsWith('--')) throw new Error(`Unexpected argument: ${arg}`);
    const key = arg.slice(2);
    if (!(key in opts) || i + 1 >= argv.length) throw new Error(`Invalid option: ${arg}`);
    const value = argv[++i];
    if (key === 'fps' || key === 'duration' || key === 'width') opts[key] = Number(value);
    else opts[key] = value;
  }
  if (!(opts.fps > 0) || !(opts.duration > 0) || !(opts.width > 0)) {
    throw new Error('--fps, --duration and --width must be positive numbers');
  }
  const match = /^(\d+)x(\d+)$/.exec(opts.viewport);
  if (!match) throw new Error('--viewport must be WIDTHxHEIGHT');
  opts.viewportWidth = Number(match[1]);
  opts.viewportHeight = Number(match[2]);
  return opts;
}

class CdpError extends Error {}

class Cdp {
  constructor(url) {
    this.url = url;
    this.nextId = 1;
    this.pending = new Map();
    this.waiters = [];
    this.closed = false;
    this.socket = null;
  }

  async connect() {
    if (typeof WebSocket !== 'function') {
      throw new CdpError('Node global WebSocket is required (Node 22+ or newer)');
    }
    this.socket = new WebSocket(this.url);
    await new Promise((resolve, reject) => {
      const timer = setTimeout(() => reject(new CdpError('CDP websocket open timed out')), 30000);
      this.socket.addEventListener('open', () => {
        clearTimeout(timer);
        resolve();
      }, { once: true });
      this.socket.addEventListener('error', (event) => {
        clearTimeout(timer);
        reject(new CdpError(`CDP websocket error: ${event.message || 'connection failed'}`));
      }, { once: true });
    });
    this.socket.addEventListener('message', (event) => {
      let message;
      try {
        message = JSON.parse(String(event.data));
      } catch {
        return;
      }
      this.dispatch(message);
    });
    this.socket.addEventListener('close', () => this.failAll(new CdpError('CDP websocket closed')));
  }

  dispatch(message) {
    if (message.id) {
      const pending = this.pending.get(message.id);
      if (!pending) return;
      clearTimeout(pending.timer);
      this.pending.delete(message.id);
      if (message.error) pending.reject(new CdpError(`${pending.method}: ${message.error.message}`));
      else pending.resolve(message.result || {});
      return;
    }
    for (const waiter of [...this.waiters]) {
      if (waiter.method !== message.method) continue;
      if (waiter.sessionId && waiter.sessionId !== message.sessionId) continue;
      clearTimeout(waiter.timer);
      this.waiters.splice(this.waiters.indexOf(waiter), 1);
      waiter.resolve(message.params || {});
    }
  }

  send(method, params = {}, sessionId, timeoutMs = 30000) {
    if (this.closed) return Promise.reject(new CdpError(`${method}: websocket closed`));
    const id = this.nextId++;
    const message = { id, method, params };
    if (sessionId) message.sessionId = sessionId;
    return new Promise((resolve, reject) => {
      const timer = setTimeout(() => {
        this.pending.delete(id);
        reject(new CdpError(`${method}: timed out after ${timeoutMs}ms`));
      }, timeoutMs);
      this.pending.set(id, { method, resolve, reject, timer });
      this.socket.send(JSON.stringify(message));
    });
  }

  waitFor(method, sessionId, timeoutMs = 30000) {
    return new Promise((resolve, reject) => {
      const waiter = { method, sessionId, resolve, reject, timer: null };
      waiter.timer = setTimeout(() => {
        this.waiters.splice(this.waiters.indexOf(waiter), 1);
        reject(new CdpError(`${method}: event timed out after ${timeoutMs}ms`));
      }, timeoutMs);
      this.waiters.push(waiter);
    });
  }

  failAll(error) {
    this.closed = true;
    for (const pending of this.pending.values()) {
      clearTimeout(pending.timer);
      pending.reject(error);
    }
    this.pending.clear();
    for (const waiter of this.waiters) {
      clearTimeout(waiter.timer);
      waiter.reject(error);
    }
    this.waiters = [];
  }

  close() {
    this.closed = true;
    try {
      this.socket?.close();
    } catch {
      // ignore close errors
    }
  }
}

async function waitForDevToolsPort(profileDir, child, stderr) {
  const file = path.join(profileDir, 'DevToolsActivePort');
  const deadline = Date.now() + 30000;
  while (Date.now() < deadline) {
    if (child.exitCode !== null) {
      throw new Error(`Chrome exited before DevTools was ready (${child.exitCode}): ${stderr()}`);
    }
    if (fs.existsSync(file)) {
      const lines = fs.readFileSync(file, 'utf8').trim().split(/\r?\n/);
      if (lines.length >= 2 && lines[0] && lines[1]) {
        return `ws://127.0.0.1:${lines[0]}${lines[1]}`;
      }
    }
    await new Promise((resolve) => setTimeout(resolve, 25));
  }
  throw new Error(`Chrome did not expose DevTools within 30s: ${stderr()}`);
}

async function evaluate(cdp, session, expression, awaitPromise = true) {
  const response = await cdp.send(
    'Runtime.evaluate',
    { expression, awaitPromise, returnByValue: true },
    session,
    120000,
  );
  if (response.exceptionDetails) {
    throw new Error(
      response.exceptionDetails.exception?.description || response.exceptionDetails.text,
    );
  }
  return response.result?.value;
}

async function runFfmpeg(ffmpeg, args, options = {}) {
  const child = spawn(ffmpeg, args, { stdio: options.stdio || ['ignore', 'ignore', 'pipe'] });
  let stderr = '';
  child.stderr?.setEncoding('utf8');
  child.stderr?.on('data', (chunk) => {
    stderr = `${stderr}${chunk}`.slice(-8000);
  });
  const [code] = await once(child, 'close');
  if (code !== 0) throw new Error(`ffmpeg failed (${code}): ${stderr.trim()}`);
}

async function main() {
  const opts = parseArgs(process.argv.slice(2));
  const htmlPath = path.resolve(opts.html);
  if (!fs.existsSync(htmlPath)) throw new Error(`HTML not found: ${htmlPath}`);
  const outPath = path.resolve(opts.out);
  fs.mkdirSync(path.dirname(outPath), { recursive: true });

  const profileDir = fs.mkdtempSync(path.join(os.tmpdir(), 'archify-capture-profile-'));
  const framesDir = fs.mkdtempSync(path.join(os.tmpdir(), 'archify-capture-frames-'));
  const args = [
    '--headless=new',
    '--remote-debugging-port=0',
    `--user-data-dir=${profileDir}`,
    '--disable-gpu',
    '--hide-scrollbars',
    '--disable-background-networking',
    '--disable-component-update',
    '--disable-default-apps',
    '--disable-sync',
    '--metrics-recording-only',
    '--no-first-run',
    '--no-default-browser-check',
    '--disable-background-timer-throttling',
    '--disable-backgrounding-occluded-windows',
    '--disable-renderer-backgrounding',
    '--password-store=basic',
    '--force-device-scale-factor=1',
    'about:blank',
  ];
  if (typeof process.getuid === 'function' && process.getuid() === 0) args.unshift('--no-sandbox');

  let chrome;
  let cdp;
  try {
    chrome = spawn(opts.chrome, args, { stdio: ['ignore', 'ignore', 'pipe'] });
    let chromeStderr = '';
    chrome.stderr.setEncoding('utf8');
    chrome.stderr.on('data', (chunk) => {
      chromeStderr = `${chromeStderr}${chunk}`.slice(-8000);
    });

    const wsUrl = await waitForDevToolsPort(profileDir, chrome, () => chromeStderr.trim());
    cdp = new Cdp(wsUrl);
    await cdp.connect();

    const { targetInfos = [] } = await cdp.send('Target.getTargets');
    const page = targetInfos.find((target) => target.type === 'page');
    if (!page) throw new Error('Chrome did not provide a page target');
    const { sessionId: session } = await cdp.send('Target.attachToTarget', {
      targetId: page.targetId,
      flatten: true,
    });
    await cdp.send('Page.enable', {}, session);
    await cdp.send('Runtime.enable', {}, session);
    await cdp.send(
      'Emulation.setDeviceMetricsOverride',
      {
        width: opts.viewportWidth,
        height: opts.viewportHeight,
        deviceScaleFactor: 1,
        mobile: false,
      },
      session,
    );

    const url = pathToFileURL(htmlPath);
    url.searchParams.set('theme', opts.theme);
    const loaded = cdp.waitFor('Page.loadEventFired', session);
    loaded.catch(() => {});
    const navigation = await cdp.send('Page.navigate', { url: url.href }, session);
    if (navigation.errorText) throw new Error(`Navigation failed: ${navigation.errorText}`);
    await loaded;

    const setup = await evaluate(
      cdp,
      session,
      `(async () => {
        if (document.fonts && document.fonts.ready) await document.fonts.ready;
        if (!window.Archify || !Archify.motionGovernor) {
          throw new Error('This HTML does not expose Archify.motionGovernor');
        }
        Archify.motionGovernor.setMode('live', { persist: false });
        await new Promise((resolve) =>
          requestAnimationFrame(() => requestAnimationFrame(resolve)));
        const svg = document.querySelector('.diagram-container svg');
        if (!svg) throw new Error('Diagram SVG not found');
        const rect = svg.getBoundingClientRect();
        const cycle = parseFloat(getComputedStyle(svg).getPropertyValue('--flow-cycle'));
        if (!Number.isFinite(cycle) || cycle <= 0) {
          throw new Error('SVG --flow-cycle is missing or invalid');
        }
        const targets = document.getAnimations().filter((animation) => {
          const timing = animation.effect && animation.effect.getTiming
            ? animation.effect.getTiming()
            : null;
          return timing && timing.duration === cycle * 1000;
        });
        targets.forEach((animation) => animation.pause());
        if (!targets.length) {
          throw new Error('No live animations matched --flow-cycle');
        }
        window.__archifyCaptureAnimations = targets;
        return {
          rect: { x: rect.x, y: rect.y, width: rect.width, height: rect.height },
          cycle,
          targets: targets.length,
        };
      })()`,
    );

    const frames = Math.round(opts.duration * opts.fps);
    if (frames < 1) throw new Error('Duration and fps produce zero frames');
    const cycleMs = setup.cycle * 1000;
    const clip = {
      x: Math.round(setup.rect.x),
      y: Math.round(setup.rect.y),
      width: Math.round(setup.rect.width),
      height: Math.round(setup.rect.height),
      scale: 1,
    };

    for (let i = 0; i < frames; i++) {
      const time = (i / frames) * cycleMs;
      await evaluate(
        cdp,
        session,
        `(async () => {
          window.__archifyCaptureAnimations.forEach(
            (animation) => { animation.currentTime = ${time.toFixed(4)}; });
          await new Promise((resolve) =>
            requestAnimationFrame(() => requestAnimationFrame(resolve)));
          return true;
        })()`,
      );
      const shot = await cdp.send('Page.captureScreenshot', { format: 'png', clip }, session, 120000);
      fs.writeFileSync(
        path.join(framesDir, `frame_${String(i).padStart(4, '0')}.png`),
        Buffer.from(shot.data, 'base64'),
      );
    }

    const palette = path.join(framesDir, 'palette.png');
    const inputPattern = path.join(framesDir, 'frame_%04d.png');
    const scale = `scale=${opts.width}:-1:flags=lanczos`;
    await runFfmpeg(opts.ffmpeg, [
      '-hide_banner', '-loglevel', 'error', '-y',
      '-framerate', String(opts.fps), '-i', inputPattern,
      '-vf', `${scale},palettegen=stats_mode=full:max_colors=256`,
      palette,
    ]);
    const partialOut = `${outPath}.tmp.gif`;
    await runFfmpeg(opts.ffmpeg, [
      '-hide_banner', '-loglevel', 'error', '-y',
      '-framerate', String(opts.fps), '-i', inputPattern,
      '-i', palette,
      '-lavfi', `[0:v]${scale}[x];[x][1:v]paletteuse=dither=sierra2_4a:diff_mode=rectangle`,
      partialOut,
    ]);
    fs.renameSync(partialOut, outPath);
    const size = fs.statSync(outPath).size;
    console.log(
      `Wrote ${opts.out}: ${frames} frames @ ${opts.fps} fps, ` +
        `${(cycleMs / 1000 / (frames / opts.fps)).toFixed(3)}x, ` +
        `${(frames / opts.fps).toFixed(2)}s loop, ${(size / 1024 / 1024).toFixed(1)}MB`,
    );
  } finally {
    try {
      cdp?.close();
    } catch {
      // ignore
    }
    if (chrome && chrome.exitCode === null) {
      chrome.kill('SIGTERM');
      await Promise.race([once(chrome, 'close'), new Promise((resolve) => setTimeout(resolve, 3000))]);
    }
    fs.rmSync(profileDir, { recursive: true, force: true });
    fs.rmSync(framesDir, { recursive: true, force: true });
  }
}

main().catch((error) => {
  console.error(error.message || error);
  process.exitCode = 1;
});
