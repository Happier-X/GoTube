// Run with node testdata/windows-player.cjs from apps/client.
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const code = fs.readFileSync('windows-player/player.js', 'utf8');

function boot(source) {
  let xhrSetup;
  const video = { addEventListener() {}, removeAttribute() {}, load() {} };
  class Hls {
    static isSupported() { return true; }
    static Events = { ERROR: 'error' };
    constructor(opts) { xhrSetup = opts.xhrSetup; }
    on() {}
    loadSource() {}
    attachMedia() {}
  }
  const window = { addEventListener() {}, Hls };
  const document = { querySelector: () => video, getElementById: () => ({}) };
  vm.runInNewContext(code, { window, Hls, URL, document, HTMLMediaElement: { HAVE_METADATA: 1 } });
  const result = JSON.parse(window.moonPlayer({ source, commands: [], caption: '' }));
  return { result, video, xhrSetup };
}

const root = 'http://127.0.0.1:34567/gotube-live/ABCDEFGHIJKLMNOPQRSTUVWXYZ/';
const hls = boot(root + 'stream.m3u8');
assert.equal(hls.result.error, '');
const xhr = {};
hls.xhrSetup(xhr, root + 'segment');
assert.equal(xhr.withCredentials, false);
assert.throws(() => hls.xhrSetup({}, root + '../other'));
assert.throws(() => hls.xhrSetup({}, 'https://cdn.example/other'));
assert.equal(boot(root + 'stream').video.src, root + 'stream');
assert.equal(boot(root + 'stream?x').result.error, 'invalid-url');
assert.equal(boot(root.replace('gotube-live', 'gotube-mkv') + 'stream.m3u8').result.error, '');
const direct = boot('https://stream.example/normal.m3u8');
direct.xhrSetup({}, 'https://cdn.example/a.ts');
assert.throws(() => direct.xhrSetup({}, root + 'stream'));
console.log('Windows player URL and HLS request tests passed');
