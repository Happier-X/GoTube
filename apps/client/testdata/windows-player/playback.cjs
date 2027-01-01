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
    static ErrorDetails = { MANIFEST_INCOMPATIBLE_CODECS_ERROR: "incompatible", FRAG_LOAD_ERROR: "fragLoadError", AUDIO_TRACK_LOAD_TIMEOUT: "audioTrackLoadTimeOut" };
    static Events = { ERROR: "hlsError", MANIFEST_LOADED: "hlsManifest" };
    on(name, fn) { events[name] = fn; }
    startLoad(at) { events.restart = at; }
    destroy() {}
    recoverMediaError() { retries++; video.currentTime = 0; video.paused = true; }
    loadSource() {}
    attachMedia() {}
  }
  const dash = {
    initialize() {}, updateSettings() {}, on(name, fn) { events[name] = fn; }, attachSource(s) { this.url = s; },
    addRequestInterceptor(fn) { this.intercept = fn; }, getTracksFor() { return []; },
  };
  const window = {
    addEventListener(name, fn) { events[name] = fn; }, Hls: engine || Hls, MediaSource: {},
    dashjs: { MediaPlayer: Object.assign(() => ({ create: () => dash }), { events: { ERROR: "dashError", MANIFEST_LOADED: "dashManifest" } }) },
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
  return { window, send, video, events, dash, retries: () => retries };
}

// Exercise the shipped parser and audio controller with an in-memory master.
// No network, decoder or MediaSource buffer is needed for track selection.
async function alternateAudio() {
  global.self = global;
  global.location = { href: "https://example.org/" };
  global.MediaSource = { isTypeSupported: () => true };
  const Hls = require("../../windows-player/hls.min.js");
  let profile = "avc1.42e01e";
  class MemoryLoader {
    abort() {}
    destroy() {}
    load(context, config, callbacks) {
      this.context = context;
      const data = `#EXTM3U
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="main",LANGUAGE="zh",NAME="国语",DEFAULT=YES,AUTOSELECT=YES,URI="zh.m3u8"
#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID="main",LANGUAGE="en",NAME="英语",DEFAULT=NO,AUTOSELECT=YES,URI="en.m3u8"
#EXT-X-STREAM-INF:BANDWIDTH=900000,CODECS="${profile},mp4a.40.2",AUDIO="main"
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

  profile = "hvc1.1.6.L93.B0";
  global.MediaSource.isTypeSupported = type => !type.includes("hvc1");
  const rejected = player("https://example.org/unsupported.m3u8", TestHls);
  rejected.window.MediaSource = global.MediaSource;
  rejected.send();
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(rejected.send().error, "hevc-unsupported");
  rejected.events.pagehide();
}

function codecChecks() {
  const supports = type => /avc1|mp4a|ec-3/.test(type);
  const hevc = "hvc1.1.6.L93.B0,mp4a.40.2";
  for (const [rows, expected, probe] of [
    [[hevc], "hevc-unsupported", supports],
    [["avc1.42e01e,ac-3"], "dolby-unsupported", supports],
    [["avc1.42e01e,ac-3,ec-3"], "codecs-unsupported", supports],
    [[hevc, "avc1.42e01e,mp4a.40.2"], "codecs-unsupported", supports],
    [[hevc, undefined], "codecs-unsupported", supports],
    [[hevc], "codecs-unsupported", () => { throw Error(); }],
  ]) {
    const p = player("https://example.org/master.m3u8");
    p.window.MediaSource.isTypeSupported = probe;
    p.send();
    p.events.hlsManifest(null, { levels: rows.map(CODECS => ({ attrs: { CODECS } })) });
    assert.equal(p.send().error, "");
    p.events.hlsError(null, { fatal: true, type: "media", details: "incompatible" });
    assert.equal(p.send().error, expected);
    assert.equal(p.retries(), 0);
  }
  for (const code of [11, 35]) {
    const p = player("https://example.org/master.mpd");
    p.window.MediaSource.isTypeSupported = supports;
    p.send();
    const set = { mimeType: "video/mp4", Representation: [{ codecs: "hev1.1.6.L93.B0" }] };
    p.events.dashManifest({ data: { Period: [{ AdaptationSet: [set] }] } });
    p.events.dashError({ error: { code } });
    assert.equal(p.send().error, code === 35 ? "hevc-unsupported" : "dash-error");
  }
  const p = player("https://example.org/hevc.mkv");
  p.send();
  p.video.error = { code: 4 };
  p.events.error();
  assert.equal(p.send().error, "unsupported-source");
}

async function check() {
  codecChecks();
  {
    const p = player("https://cdn.example/volume.mp4");
    let atPlay;
    p.video.play = async () => { atPlay = [p.video.volume, p.video.muted]; };
    p.send(["play"], ["volume", 0]);
    assert.deepEqual(atPlay, [0, true]);
    p.send(["volume", 0.37]);
    for (const event of ["loadstart", "loadedmetadata", "canplay", "playing"]) {
      p.video.volume = 1;
      p.video.muted = true;
      p.events[event]();
      assert.deepEqual([p.video.volume, p.video.muted], [0.37, false]);
    }
    p.send(["volume", NaN], ["volume", Infinity], ["volume", null]);
    assert.equal(p.video.volume, 0.37);
    p.send(["volume", -1]);
    assert.deepEqual([p.video.volume, p.video.muted], [0, true]);
    p.send(["volume", 2]);
    assert.deepEqual([p.video.volume, p.video.muted], [1, false]);
    const h = player("https://cdn.example/volume.m3u8");
    h.send(["volume", 0.5], ["play"]);
    h.events.hlsError(null, { type: "media", fatal: true });
    h.send(["volume", 0]);
    h.video.volume = 1;
    h.video.muted = false;
    h.events.loadedmetadata();
    assert.deepEqual([h.video.volume, h.video.muted], [0, true]);
  }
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
  assert.equal(native.send().error, "unsupported-source");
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
