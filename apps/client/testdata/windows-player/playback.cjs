// Run with node testdata/windows-player/playback.cjs from apps/client.
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const script = readFileSync("windows-player/player.js", "utf8");

function player(source, engine) {
  const events = {};
  const video = {
    after(image) { events.overlay = image; },
    paused: true, readyState: 1, currentTime: 42, duration: 120, playbackRate: 1,
    addEventListener(name, fn) { events[name] = fn; },
    removeEventListener(name) { delete events[name]; },
    plays: 0, loads: 0, preload: "metadata",
    async play() { this.plays++; this.paused = false; },
    pause() { this.paused = true; },
    load() { this.loads++; }, removeAttribute(name) { delete this[name]; },
  };
  let retries = 0;
  class Hls {
    static isSupported() { return true; }
    static ErrorTypes = { MEDIA_ERROR: "media", NETWORK_ERROR: "network" };
    static ErrorDetails = { MANIFEST_INCOMPATIBLE_CODECS_ERROR: "incompatible", FRAG_LOAD_ERROR: "fragLoadError", AUDIO_TRACK_LOAD_TIMEOUT: "audioTrackLoadTimeOut" };
    static Events = { ERROR: "hlsError", MANIFEST_LOADED: "hlsManifest", FRAG_BUFFERED: "fragment" };
    constructor() {
      events.hls = this;
      this.config = { maxBufferLength: 30, maxMaxBufferLength: 600, maxBufferSize: 60000000 };
    }
    pauseBuffering() { events.stops = (events.stops || 0) + 1; }
    resumeBuffering() { events.resumes = (events.resumes || 0) + 1; }
    on(name, fn) { events[name] = fn; }
    startLoad(at) { events.restart = at; }
    destroy() { events.destroyed = (events.destroyed || 0) + 1; }
    recoverMediaError() { retries++; video.currentTime = 0; video.paused = true; }
    loadSource() {}
    attachMedia() {}
  }
  const dash = {
    buffer: { bufferTimeDefault: 18, bufferTimeAtTopQuality: 30, bufferTimeAtTopQualityLongForm: 60 },
    getSettings() { return { streaming: { buffer: this.buffer } }; },
    updateSettings({ streaming }) { Object.assign(this.buffer, streaming.buffer); },
    reset() { this.resets = (this.resets || 0) + 1; },
    initialize() {}, on(name, fn) { events[name] = fn; }, attachSource(s) { this.url = s; },
    addRequestInterceptor(fn) { this.intercept = fn; }, getTracksFor() { return []; },
  };
  const window = {
    addEventListener(name, fn) { events[name] = fn; }, Hls: engine || Hls, MediaSource: {},
    dashjs: { MediaPlayer: Object.assign(() => ({ create: () => dash }), { events: { ERROR: "dashError", MANIFEST_LOADED: "dashManifest" } }) },
  };
  runInNewContext(script, {
    window, URL, Hls: window.Hls, HTMLMediaElement: { HAVE_METADATA: 1, HAVE_CURRENT_DATA: 2, HAVE_FUTURE_DATA: 3 }, MediaError: { MEDIA_ERR_DECODE: 3, MEDIA_ERR_SRC_NOT_SUPPORTED: 4 },
    document: {
      querySelector: () => video, getElementById: () => ({}),
      createElement(tag) {
        if (tag === "canvas") return events.canvas;
        assert.equal(tag, "img");
        return { remove() { delete events.overlay; } };
      },
    },
    setTimeout(fn, ms) { events.timeout = fn; events.delay = ms; return fn; },
    clearTimeout(fn) { if (events.timeout === fn) delete events.timeout; },
  });
  let id = 0;
  const poll = (staging, ...ops) => JSON.parse(window.moonPlayer({
    source, staging, commands: ops.map(([name, value]) => ({ name, value, id: ++id })),
  }));
  return { window, send: poll.bind(null, false), stage: poll.bind(null, true), video, events, dash, retries: () => retries };
}

function frameChecks() {
  const source = "https://example.org/next.mp4";
  const frame = "/9j/2Q==";
  const p = player(source);
  const capture = p.window.moonPlayer.captureFrame;
  let data = frame;
  p.events.canvas = {
    getContext() { return { drawImage(...args) { p.events.draw = args; } }; },
    toDataURL(type) { return "data:" + type + ";base64," + data; },
  };
  assert.equal(capture(), null);
  for (const [w, h, width, height] of [[1920, 1080, 960, 540], [1080, 1920, 540, 960], [320, 180, 320, 180]]) {
    Object.assign(p.video, { videoWidth: w, videoHeight: h, readyState: 2 });
    assert.equal(capture(), frame);
    assert.deepEqual(p.events.draw, [p.video, 0, 0, width, height]);
  }
  data = Buffer.alloc(512 * 1024).toString("base64");
  assert.equal(capture(), data);
  data = Buffer.alloc(512 * 1024 + 1).toString("base64");
  assert.equal(capture(), null);
  p.events.canvas.toDataURL = () => { throw new Error("SecurityError"); };
  assert.equal(capture(), null);
  assert.equal(p.send().error, "");

  const staged = player(source);
  staged.stage();
  Object.assign(staged.video, { readyState: 2, videoWidth: 1280, videoHeight: 720 });
  staged.window.moonPlayer({ source, frame });
  assert.equal(staged.events.overlay, undefined);

  for (const event of ["firstFrame", "loadeddata", "error", "timeout", "pagehide", "dashError"]) {
    const { window, video, events } = player(source);
    if (event === "firstFrame") {
      video.requestVideoFrameCallback = fn => { events.firstFrame = fn; return 1; };
      video.cancelVideoFrameCallback = id => { assert.equal(id, 1); delete events.firstFrame; };
    }
    const show = () => window.moonPlayer({ source: event === "dashError" ? source + ".mpd" : source, frame });
    show();
    assert.equal(events.overlay.src, "data:image/jpeg;base64," + frame);
    assert.equal(events.delay, 8000);
    if (event === "error") video.error = { code: 2 };
    events[event]({});
    assert.equal(events.overlay, undefined);
    assert.equal(events.firstFrame, undefined);
    assert.equal(events.timeout, undefined);
    show();
    assert.equal(events.overlay, undefined);
  }
}

frameChecks();

{
  const src = "http://127.0.0.1:3124/gotube-live/" + "A".repeat(26) + "/stream.mp4";
  const p = player(src);
  assert.equal(p.send(["volume", 0.25], ["rate", 1.5], ["seek", 12], ["play"]).error, "");
  assert.equal(p.video.src, src);
  assert.equal(p.video.volume, 0.25);
  assert.equal(p.video.playbackRate, 1.5);
  assert.equal(p.video.currentTime, 12);
  assert.equal(player(src + "?x").send().error, "invalid-url");
}

function stageChecks() {
  for (const ext of ["mp4", "m3u8", "mpd"]) {
    const url = "https://example.org/next." + ext;
    const { stage, send, video, events, dash } = player(url);
    video.currentTime = 0;
    video.readyState = 0;
    assert.equal(stage(["play"], ["volume", 0.64]).ready, false);
    assert.deepEqual([video.volume, video.muted, video.paused, video.plays], [0, true, true, 0]);
    const loads = video.loads;
    const engine = events.hls;
    if (engine) assert.equal(engine.config.maxMaxBufferLength, 8);
    if (ext === "mpd") assert.deepEqual(Object.values(dash.buffer), [8, 8, 8]);
    events.click();
    video.readyState = 3;
    for (const name of ["loadstart", "loadedmetadata", "canplay", "play", "playing", "volumechange"]) {
      Object.assign(video, { muted: false, volume: 1, paused: false });
      events[name]();
      assert.deepEqual([video.volume, video.muted, video.paused], [0, true, true]);
    }
    video.buffered = { length: 2, start: i => [0, 15][i], end: i => [2.125, 30][i] };
    assert.equal(stage().bufferedPosition, 2125);
    assert.equal(video.preload, "auto");
    assert.equal(events.stops, undefined);
    video.buffered.end = i => [8.125, 30][i];
    events.fragment?.();
    events.progress();
    const state = stage();
    assert.deepEqual([state.ready, state.playing, state.buffering, state.bufferedPosition], [true, false, false, 8125]);
    assert.equal(video.plays, 0);
    if (engine) assert.equal(events.stops, 1);
    if (ext === "mp4") assert.equal(video.preload, "metadata");
    assert.equal(send(["rate", 1.5]).playing, true);
    send();
    assert.deepEqual([video.volume, video.muted, video.plays, video.playbackRate], [0.64, false, 1, 1.5]);
    for (const rate of [0.5, 0.75, 1, 1.25, 1.5, 2]) {
      send(["rate", rate]);
      assert.deepEqual([video.defaultPlaybackRate, video.playbackRate, video.plays], [rate, rate, 1]);
    }
    assert.equal(video.loads, loads);
    assert.equal(video.preload, "auto");
    events.timeout();
    assert.equal(video.preload, "auto");
    if (engine) {
      assert.equal(engine, events.hls);
      assert.equal(events.resumes, 1);
      assert.deepEqual(Object.values(engine.config), [30, 600, 60000000]);
    }
    assert.deepEqual(Object.values(dash.buffer), [18, 30, 60]);

    const failed = player(url);
    failed.stage(["play"]);
    if (ext === "m3u8") failed.events.hlsError(null, { fatal: true, type: "network" });
    else if (ext === "mpd") failed.events.dashError({});
    else {
      failed.video.error = { code: 2 };
      failed.events.error();
    }
    const report = failed.stage();
    assert.ok(report.error);
    assert.equal(report.ready, false);
    assert.equal(failed.video.src, undefined);
    assert.ok(failed.video.loads > 0);
    failed.send(["play"]);
    failed.events.timeout();
    failed.events.playing();
    failed.events.click();
    failed.events.pagehide();
    assert.equal(failed.video.plays, 0);
    if (ext === "m3u8") assert.equal(failed.events.destroyed, 1);
    if (ext === "mpd") assert.equal(failed.dash.resets, 1);
  }
  const p = player("https://example.org/early.m3u8");
  p.stage(["play"]);
  p.send(["play"], ["pause"], ["volume", 0]);
  assert.equal(p.video.plays, 0);
  assert.equal(p.events.resumes, undefined);
  assert.equal(p.events.hls.config.maxBufferLength, 30);
  p.send(["play"]);
  assert.equal(p.video.muted, true);
  p.events.hlsError(null, { fatal: true, type: "media" });
  p.send(["play"]);
  assert.equal(p.video.plays, 1);
  p.events.loadedmetadata();
  assert.equal(p.video.currentTime, 42);
  assert.equal(p.video.plays, 2);

  const sparse = player("https://example.org/slow.mp4");
  sparse.video.duration = NaN;
  sparse.stage(["seek", 55]);
  sparse.events.timeout();
  assert.equal(sparse.video.preload, "metadata");
  sparse.video.duration = 90;
  sparse.events.durationchange();
  assert.equal(sparse.video.currentTime, 42);
  sparse.send(["play"], ["volume", 0.3]);
  assert.equal(sparse.video.currentTime, 55);
  assert.equal(sparse.video.volume, 0.3);
  assert.equal(sparse.video.preload, "auto");

  const broken = player("https://example.org/broken.mpd");
  broken.stage();
  broken.dash.updateSettings = () => { throw Error(); };
  assert.equal(broken.send(["play"]).error, "dash-error");
  assert.equal(broken.dash.resets, 1);
  assert.equal(broken.video.plays, 0);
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
  let instance;
  class TestHls extends Hls {
    static isSupported() { return true; }
    constructor(options) {
      super({ ...options, loader: MemoryLoader, autoStartLoad: false });
      instance = this;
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

  const next = player("https://example.org/next.m3u8", TestHls);
  assert.equal(next.stage().error, "");
  await Promise.resolve();
  const staged = instance;
  assert.equal(staged.config.maxBufferLength, 8);
  next.video.buffered = { length: 1, start: () => 0, end: () => 52 };
  next.events.progress();
  assert.equal(next.send(["play"]).playing, true);
  assert.equal(instance, staged);
  for (const key of ["maxBufferLength", "maxMaxBufferLength", "maxBufferSize"])
    assert.equal(staged.config[key], Hls.DefaultConfig[key]);
  next.events.pagehide();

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
  stageChecks();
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
