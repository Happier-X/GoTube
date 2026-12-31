// Offline, real HTTP and child processes. All fixtures are synthetic.
import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { createHash } from 'node:crypto';
import { once } from 'node:events';
import { mkdir, mkdtemp, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { test } from 'node:test';
import { runtimeServer } from './server.mjs';

async function fixture(t, entries) {
  const temp = await mkdtemp(join(tmpdir(), 'gotube-spider-'));
  const root = join(temp, 'sites');
  let server;
  t.after(async () => {
    if (server?.listening) await new Promise(resolve => server.close(resolve));
    await rm(temp, {recursive:true, force:true});
  });
  await mkdir(root);
  async function local(file, source) {
    await writeFile(join(root, file), source);
    return {file, sha256:createHash('sha256').update(source).digest('hex')};
  }
  const manifest = join(root, 'config.json');
  await writeFile(manifest, JSON.stringify(await entries(local)));
  server = await runtimeServer(manifest);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  const base = 'http://127.0.0.1:' + server.address().port;
  return async (path, expected = 200, options) => {
    const res = await fetch(base + path, {...options, signal:AbortSignal.timeout(12000)});
    assert.equal(res.status, expected, path);
    assert.equal(res.headers.get('cache-control'), 'no-store');
    const data = await res.json();
    if (expected !== 200) assert.deepEqual(data, {});
    return data;
  };
}

const nodeSource = `
export default class {
  init(ext, key) { this.config = [key,ext]; }
  homeContent(show) { return {config:this.config,show}; }
  homeVideoContent() { return JSON.stringify([{vod_id:"home"}]); }
  async categoryContent(id,page,show,filters) { return {id,page,show,filters}; }
  async searchContent(word,quick,page) { return [{vod_name:word,quick,page}]; }
  detailContent(ids) { return {vod_id:ids[0]}; }
  playerContent(flag,id) { return "https://media.example/" + flag + "/" + id; }
}`;

test('Node Spider uses both GoTube T4 and Spider Server query forms', async t => {
  const get = await fixture(t, async local => ({
    demo: {engine:'node', siteKey:'fixed', ext:'reviewed', ...await local('site.mjs', nodeSource)},
  }));
  assert.deepEqual(await get('/demo?siteKey=ignored&file=ignored'), {config:['fixed','reviewed'], show:true});
  assert.deepEqual(await get('/demo?do=homeVod'), {list:[{vod_id:'home'}]});
  const filters = {year:'2026',area:'国内'};
  const ext = Buffer.from(JSON.stringify(filters)).toString('base64url');
  for (const q of ['ac=detail&t=7', 'do=category&tid=7']) {
    assert.deepEqual(await get('/demo?' + q + '&pg=3&ext=' + ext), {id:'7',page:3,show:true,filters});
  }
  for (const q of ['wd=春', 'do=search&key=春']) {
    assert.deepEqual(await get('/demo?' + q + '&pg=2'), {list:[{vod_name:'春',quick:false,page:2}]});
  }
  for (const q of ['ac=detail&ids=abc', 'do=detail&ids=abc']) {
    assert.deepEqual(await get('/demo?' + q), {list:[{vod_id:'abc'}]});
  }
  for (const q of ['play=ep', 'do=player&id=ep']) {
    assert.deepEqual(await get('/demo?' + q + '&flag=hd'), {url:'https://media.example/hd/ep'});
  }
});

test('drpy2 delegates the rule text to the manifest-pinned interpreter', async t => {
  const get = await fixture(t, async local => {
    const rule = await local('rule.js', 'var rule = {title:"本地规则"};');
    const parser = await local('interpreter.mjs', `
      export function __jsEvalReturn() {
        return {
          async init(source, site, ext) { this.config = [source,site,ext]; },
          home() { return {config:this.config}; }
        };
      }`);
    const approved = {engine:'drpy2', siteKey:'film', ext:'a', ...rule,
      interpreter:parser.file, interpreterSHA256:parser.sha256};
    return {approved, badInterpreter:{...approved, interpreterSHA256:rule.sha256}};
  });
  assert.deepEqual(await get('/approved?interpreter=ignored'), {config:['var rule = {title:"本地规则"};','film','a']});
  await get('/badInterpreter', 502);
});

for (const [engine, bin, file, source] of [
  ['python', process.env.TVBOX_PYTHON || 'python3', 'plugin.py', `
class Spider:
    def init(self, ext): self.ext = ext
    def detailContent(self, ids): return {"vod_id": ids[0], "vod_name": self.ext}
    def playerContent(self, flag, value, vip): return {"url":"https://media.example/" + flag + "/" + value}
`],
  ['php', process.env.TVBOX_PHP || 'php', 'plugin.php', `<?php
return new class {
    private $ext;
    function init($ext) { $this->ext = $ext; }
    function detailContent($ids) { return ['vod_id'=>$ids[0], 'vod_name'=>$this->ext]; }
    function playerContent($flag, $value, $vip) { return ['url'=>'https://media.example/'.$flag.'/'.$value]; }
};`],
]) {
  test(engine + ' worker resolves detail and player via HTTP', async t => {
    const check = spawnSync(bin, ['--version'], {windowsHide:true});
    if (check.error?.code === 'ENOENT') return t.skip(engine + ' not installed');
    assert.equal(check.status, 0);
    const get = await fixture(t, async local => ({
      fixture:{engine, ext:'影片', ...await local(file, source)},
    }));
    assert.deepEqual(await get('/fixture?ids=42'), {list:[{vod_id:'42', vod_name:'影片'}]});
    assert.deepEqual(await get('/fixture?do=player&flag=line&id=ep'), {url:'https://media.example/line/ep'});
  });
}

test('invalid files, operations and parameters fail without plugin details', async t => {
  const get = await fixture(t, async local => {
    const entry = await local('site.mjs', nodeSource);
    return {
      demo:{engine:'node', ...entry},
      wrongDigest:{engine:'node', ...entry, sha256:'0'.repeat(64)},
      outside:{engine:'node', ...await local('../other.mjs', nodeSource)},
      failure:{engine:'node', ...await local('failure.mjs', 'throw Error("local plugin detail")')},
    };
  });
  for (const site of ['wrongDigest','outside','failure']) await get('/' + site, 502);
  for (const query of ['pg=0','pg=1.5','do=init','do=detail','do=category','do=player','t=1&ext=bad']) {
    await get('/demo?' + query, 400);
  }
  await get('/unknown', 404);
  await get('/demo', 404, {method:'POST'});
  await get('/demo', 404, {headers:{Origin:'https://example.invalid'}});
});
