// Run with node testdata/windows-player/playback.cjs from apps/client.
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const script = readFileSync("windows-player/player.js", "utf8");

function player(source, engine) {
  const events = {};
  const video = {
    paused: true, readyState: 1, currentTime: 42, duration: 120, playbackRate: 1,
    addEventListener(name, fn) { events[name] = fn; },
    removeEventListener(name) { delete events[name]; },
    async play() { this.paused = false; },
    pause() { this.paused = true; },
    load() {}, removeAttribute() {},
  };
  let retries = 0;
  class Hls {
    static isSupported() { return true; }
    static ErrorTypes = { MEDIA_ERROR: "media", NETWORK_ERROR: "network" };
    static ErrorDetails = { FRAG_LOAD_ERROR: "fragLoadError", AUDIO_TRACK_LOAD_TIMEOUT: "audioTrackLoadTimeOut" };
    static Events = { ERROR: "hlsError" };
    on(name, fn) { events[name] = fn; }
    startLoad(at) { events.restart = at; }
    destroy() {}
    recoverMediaError() { retries++; video.currentTime = 0; video.paused = true; }
    loadSource() {}
    attachMedia() {}
  }
  const dash = {
    initialize() {}, updateSettings() {}, on() {}, attachSource(s) { this.url = s; },
    addRequestInterceptor(fn) { this.intercept = fn; }, getTracksFor() { return []; },
  };
  const window = {
    addEventListener(name, fn) { events[name] = fn; }, Hls: engine || Hls, MediaSource: {},
    dashjs: { MediaPlayer: Object.assign(() => ({ create: () => dash }), { events: {} }) },
  };
  runInNewContext(script, {
    window, URL, Hls: window.Hls, HTMLMediaElement: { HAVE_METADATA: 1, HAVE_FUTURE_DATA: 3 }, MediaError: { MEDIA_ERR_DECODE: 3, MEDIA_ERR_SRC_NOT_SUPPORTED: 4 },
    document: { querySelector: () => video, getElementById: () => ({}) },
    setTimeout(fn) { events.timeout = fn; },
  });
  let id = 0;
  const send = (...ops) => JSON.parse(window.moonPlayer({
    source, commands: ops.map(([name, value]) => ({ name, value, id: ++id })),
  }));
  return { send, video, events, dash, retries: () => retries };
}

// Exercise the shipped parser and audio controller with an in-memory master.
// No network, decoder or MediaSource buffer is needed for track selection.
async function alternateAudio() {
  global.self = global;
  global.location = { href: "https://example.org/" };
  global.MediaSource = { isTypeSupported: () => true };
  const Hls = require("../../windows-player/hls.min.js");
  class MemoryLoader {
    abort() {}
    destroy() {}
    load(context, config, callbacks) {
      this.context = context;
      const data = `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="main",LANGUAGE="zh",NAME="国语",DEFAULT=YES,AUTOSELECT=YES,URI="zh.m3u8"
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="main",LANGUAGE="en",NAME="英语",DEFAULT=NO,AUTOSELECT=YES,URI="en.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=900000,CODECS="avc1.42e01e,mp4a.40.2",AUDIO="main"
video.m3u8`;
      queueMicrotask(() => callbacks.onSuccess({ url: context.url, data }, { parsing: {}, loading: {} }, context, null));
    }
  }
  class TestHls extends Hls {
    static isSupported() { return true; }
    constructor(options) {
      super({ ...options, loader: MemoryLoader, autoStartLoad: false });
    }
    attachMedia() {
      queueMicrotask(() => this.trigger(Hls.Events.LEVEL_SWITCHING, { level: 0 }));
    }
  }
  const p = player("https://example.org/master.m3u8", TestHls);
  assert.equal(p.send().error, "");
  await Promise.resolve();
  assert.deepEqual(p.send().audio, [{ label: "国语", selected: true }, { label: "英语", selected: false }]);
  assert.equal(p.send(["audio", 1]).audio[1].selected, true);
  assert.equal(p.send(["audio", 99]).audio[1].selected, true);
  p.events.pagehide();
}

async function check() {
  await alternateAudio();
  const base = "http://127.0.0.1:3124/gotube-live/" + "A".repeat(26) + "/";
  const { send, dash } = player(base + "stream.mpd");
  const unsupported = { isSupported: () => false };
  const native = player("https://example.org/master.m3u8", unsupported);
  native.video.canPlayType = () => "maybe";
  assert.equal(native.send().error, "");
  assert.equal(native.video.src, "https://example.org/master.m3u8");
  native.video.error = { code: 4 };
  native.events.error();
  assert.equal(native.send().error, "media-error");
  const local = player(base + "stream.m3u8", unsupported);
  local.video.canPlayType = () => "probably";
  assert.equal(local.send().error, "hls-unavailable");
  const failure = { type: "network", fatal: true, details: "fragLoadError", response: { code: 503 } };
  for (const code of [403, 404]) {
    const h = player(base + "stream.m3u8");
    h.send();
    h.events.hlsError(null, { ...failure, response: { code } });
    assert.equal(h.send().error, "hls-error");
    assert.equal(h.events.timeout, undefined);
  }
  for (const leave of [false, true]) {
    const h = player(base + "stream.m3u8");
    h.send(["play"]);
    h.events.hlsError(null, failure);
    h.send(["pause"]);
    if (leave) h.events.pagehide();
    h.events.timeout();
    assert.equal(h.events.restart, leave ? undefined : 42);
    assert.equal(h.video.paused, true);
    if (!leave) {
      h.events.hlsError(null, failure);
      assert.equal(h.send().error, "hls-error");
    }
  }
  assert.equal(send().error, "");
  assert.equal(dash.url, base + "stream.mpd");
  const original = { id: "a", lang: "zh", labels: [{ text: "国语" }] };
  const dub = { id: "b", lang: "en", labels: [{ text: "英语" }] };
  let group = [original, dub], selected = original;
  dash.getTracksFor = () => group;
  dash.getCurrentTrackFor = () => ({ ...selected });
  dash.setCurrentTrack = track => { selected = track; };
  assert.deepEqual(send().audio, [{ label: "国语", selected: true }, { label: "英语", selected: false }]);
  group = [dub, original];
  assert.equal(send(["audio", 1]).audio[0].selected, true);
  group = [dub, { id: "c", lang: "ja" }];
  send(["audio", 1]);
  assert.equal(selected, dub);
  assert.equal((await dash.intercept({ url: "seg" })).credentials, "omit");
  for (const url of ["../other", "https://else.example/seg", "http://127.0.0.1:3125/seg"])
    await assert.rejects(dash.intercept({ url }));
  const stalled = player("https://cdn.example/file.mp4");
  stalled.video.buffered = { length: 2, start: i => [10, 70][i], end: i => [43.25, 99][i] };
  const waiting = stalled.send(["play"]);
  assert.equal(waiting.bufferedPosition, 43250);
  assert.equal(waiting.buffering, true);
  assert.equal(stalled.send(["pause"]).buffering, false);
  for (const pause of [true, false]) {
    const h = player("https://cdn.example/demo.m3u8");
    h.send(["play"], ["rate", 1.5]);
    h.events.hlsError(null, { type: "media", fatal: true });
    h.video.error = { code: 3 };
    h.events.error();
    assert.equal(h.retries(), 1);
    assert.equal(h.send().position, 42);
    h.send(["seek", 62], ["seek", 78]);
    if (pause) h.send(["pause"]);
    h.events.loadedmetadata();
    assert.equal(h.video.currentTime, 78);
    h.events.timeout();
    assert.equal(h.video.paused, pause);
    assert.equal(h.video.playbackRate, 1.5);
    assert.equal(h.send().error, "");
    h.events.error();
    assert.equal(h.send().error, "decode-error");
    assert.equal(h.retries(), 1);
  }
  console.log("Windows playback checks passed");
}
check().catch(e => { console.error(e); process.exitCode = 1; });
