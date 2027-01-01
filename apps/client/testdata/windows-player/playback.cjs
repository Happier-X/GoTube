// Run with node testdata/windows-player/playback.cjs from apps/client.
const assert = require("node:assert/strict");
const { readFileSync } = require("node:fs");
const { runInNewContext } = require("node:vm");
const script = readFileSync("windows-player/player.js", "utf8");

function player(source) {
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
    static ErrorTypes = { MEDIA_ERROR: "media" };
    static Events = { ERROR: "hlsError" };
    on(name, fn) { events[name] = fn; }
    recoverMediaError() { retries++; video.currentTime = 0; video.paused = true; }
    loadSource() {}
    attachMedia() {}
  }
  const dash = {
    initialize() {}, updateSettings() {}, on() {}, attachSource(s) { this.url = s; },
    addRequestInterceptor(fn) { this.intercept = fn; }, getTracksFor() { return []; },
  };
  const window = {
    addEventListener() {}, Hls, MediaSource: {},
    dashjs: { MediaPlayer: Object.assign(() => ({ create: () => dash }), { events: {} }) },
  };
  runInNewContext(script, {
    window, URL, Hls, HTMLMediaElement: { HAVE_METADATA: 1, HAVE_FUTURE_DATA: 3 }, MediaError: { MEDIA_ERR_DECODE: 3 },
    document: { querySelector: () => video, getElementById: () => ({}) },
    setTimeout(fn) { events.timeout = fn; },
  });
  let id = 0;
  const send = (...ops) => JSON.parse(window.moonPlayer({
    source, commands: ops.map(([name, value]) => ({ name, value, id: ++id })),
  }));
  return { send, video, events, dash, retries: () => retries };
}

async function check() {
  const base = "http://127.0.0.1:3124/gotube-live/" + "A".repeat(26) + "/";
  const { send, dash } = player(base + "stream.mpd");
  assert.equal(send().error, "");
  assert.equal(dash.url, base + "stream.mpd");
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
    if (pause) h.send(["pause"]);
    h.events.loadedmetadata();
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
