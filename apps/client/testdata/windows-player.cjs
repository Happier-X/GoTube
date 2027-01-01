// Run with node testdata/windows-player.cjs from apps/client.
const fs = require('node:fs');
const vm = require('node:vm');
const assert = require('node:assert/strict');
const code = fs.readFileSync('windows-player/player.js', 'utf8');

function boot(source, alternatives) {
  let xhrSetup;
  const video = { addEventListener() {}, removeAttribute() {}, load() {} };
  class Hls {
    static isSupported() { return true; }
    static Events = { ERROR: 'error' };
    constructor(opts) { xhrSetup = opts.xhrSetup; this.audioTracks = alternatives; this.audioTrack = 0; }
    on() {}
    loadSource() {}
    attachMedia() {}
  }
  const window = { addEventListener() {}, Hls };
  const document = { querySelector: () => video, getElementById: () => ({}) };
  vm.runInNewContext(code, { window, Hls, URL, document, HTMLMediaElement: { HAVE_METADATA: 1 } });
  const result = JSON.parse(window.moonPlayer({ source, commands: [], caption: '' }));
  let serial = 0;
  const choose = value => JSON.parse(window.moonPlayer({ source, commands: [{ id: ++serial, name: 'audio', value }], caption: '' })).audio;
  return { result, video, xhrSetup, choose };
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
const multi = boot('https://stream.example/a.m3u8', [{ name: '中文' }, { lang: 'en' }]);
assert.deepEqual(multi.choose(1), [{ label: '中文', selected: false }, { label: 'en', selected: true }]);
assert.equal(multi.choose(-1)[1].selected, true);
const file = boot('https://stream.example/a.mp4');
assert.deepEqual(file.result.audio, []);
file.video.audioTracks = [{ language: 'zh', enabled: true }, { label: 'English', enabled: false }];
// A selection made before the menu reports newly discovered tracks is stale.
assert.deepEqual(file.choose(1), [{ label: 'zh', selected: true }, { label: 'English', selected: false }]);
assert.equal(file.choose(1)[1].selected, true);
assert.equal(file.video.audioTracks[0].enabled, false);
assert.equal(file.choose(99)[1].selected, true);
console.log('Windows player URL, HLS request and audio track tests passed');
