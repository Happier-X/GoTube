// Run separately from GoTube. Only local, operator-reviewed entries may run.
import { createHash } from 'node:crypto';
import { execFile } from 'node:child_process';
import { readFile, realpath, stat } from 'node:fs/promises';
import { createServer } from 'node:http';
import { dirname, isAbsolute, relative, resolve } from 'node:path';
import { fileURLToPath } from 'node:url';

const workers = dirname(fileURLToPath(import.meta.url));
const limit = 192 * 1024;

async function checkedFile(root, file, digest) {
  const path = await realpath(resolve(root, file));
  const local = relative(root, path);
  if (!local || isAbsolute(local) || local.startsWith('..')) throw Error('path');
  const info = await stat(path);
  if (!info.isFile() || info.size > 8 * 1024 * 1024 ||
      createHash('sha256').update(await readFile(path)).digest('hex') !== digest)
    throw Error('unapproved entry');
  return path;
}

// Accept both GoTube's single-site T4 queries and Spider Server's do= dialect.
function requestPlan(q) {
  const op = q.get('do') || (q.has('play') ? 'play' : q.has('ids') ? 'detail'
    : q.has('wd') ? 'search' : q.has('t') ? 'category' : 'home');
  const page = Number(q.get('pg') ?? 1);
  if (!Number.isSafeInteger(page) || page < 1) return;
  let value;
  switch (op) {
    case 'search': value = q.get('wd') ?? q.get('key'); break;
    case 'category': value = q.get('t') ?? q.get('tid'); break;
    case 'detail': value = q.get('ids'); break;
    case 'player': case 'play': value = q.get('play') ?? q.get('id'); break;
    case 'home': case 'homeVod': value = ''; break;
    default: return;
  }
  const flag = q.get('flag') || '';
  if (value == null || value.length > 8192 || flag.length > 512) return;
  let filters = {};
  if (op === 'category' && q.has('ext')) {
    const raw = q.get('ext');
    if (raw.length > 4096 || !/^[\w-]+={0,2}$/.test(raw)) return;
    try {
      filters = JSON.parse(Buffer.from(raw, 'base64url'));
    } catch { return; }
    if (!filters || typeof filters !== 'object' || Array.isArray(filters) ||
        Object.values(filters).some(v => typeof v !== 'string')) return;
  }
  return {op: op === 'player' ? 'play' : op, value, page, flag, filters};
}

async function execute(root, config, call, signal) {
  const {engine, file, sha256, ext = '', siteKey, interpreter, interpreterSHA256} = config;
  const entry = await checkedFile(root, file, sha256);
  const input = {...call, ext, siteKey, engine};
  let bin, args;
  switch (engine) {
    case 'python':
      bin = process.env.TVBOX_PYTHON || 'python3';
      args = ['-I', '-B', resolve(workers, 'python_worker.py'), entry];
      break;
    case 'php':
      bin = process.env.TVBOX_PHP || 'php';
      args = ['-d', 'allow_url_include=0', resolve(workers, 'php_worker.php'), entry];
      break;
    case 'node': case 'drpy2':
      if (engine === 'drpy2')
        input.interpreter = await checkedFile(root, interpreter, interpreterSHA256);
      bin = process.execPath;
      args = [resolve(workers, 'node_worker.mjs'), entry];
      break;
    default: throw Error('runtime');
  }
  // Workers get no GoTube environment, cookies or HTTP headers. Native modules
  // still run with the OS permissions of this service, not in a JS sandbox.
  const env = {PATH: process.env.PATH, LANG: 'C.UTF-8'};
  if (process.platform === 'win32') env.SystemRoot = process.env.SystemRoot;
  const out = await new Promise((ok, fail) => {
    const proc = execFile(bin, args, {
      cwd: dirname(entry), env, windowsHide: true, signal,
      timeout: 7000, killSignal: 'SIGKILL', maxBuffer: limit,
    }, (err, stdout) => err ? fail(err) : ok(stdout));
    proc.stdin.on('error', fail);
    proc.stdin.end(JSON.stringify(input));
  });
  let data = JSON.parse(out);
  if (Array.isArray(data)) data = {list: data};
  if (call.op === 'detail' && data?.vod_id != null) data = {list:[data]};
  if (!data || typeof data !== 'object') throw Error('reply');
  return JSON.stringify(data);
}

export async function runtimeServer(manifest) {
  const root = dirname(await realpath(manifest));
  const sites = JSON.parse(await readFile(manifest, 'utf8'));
  let running = 0;
  return createServer({maxHeaderSize: 32768}, async (req, res) => {
    res.setHeader('Cache-Control', 'no-store');
    res.setHeader('Content-Type', 'application/json');
    const reject = code => { res.statusCode = code; res.end('{}'); };
    const id = /^\/([A-Za-z0-9_-]{1,100})(?:\?|$)/.exec(req.url)?.[1];
    if (req.method !== 'GET' || req.headers.origin || !id || !Object.hasOwn(sites,id))
      return reject(404);
    const call = requestPlan(new URL(req.url,'http://localhost').searchParams);
    if (!call) return reject(400);
    if (running >= 4) return reject(503);
    const abort = new AbortController();
    res.on('close', () => abort.abort());
    running++;
    try {
      res.end(await execute(root, sites[id], call, abort.signal));
    } catch {
      if (!res.destroyed) reject(502);
    } finally {
      running--;
    }
  });
}

if (process.argv[1] && resolve(process.argv[1]) === fileURLToPath(import.meta.url)) {
  const server = await runtimeServer(process.argv[2]);
  server.listen(Number(process.env.TVBOX_PORT || 5757), '127.0.0.1');
}
