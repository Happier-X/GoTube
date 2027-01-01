"use strict";

const video = document.querySelector("video");
let playerVolume = 1;
const stageSeconds = 8;
let staging = false;
let stageFull = false;
let normalBuffer;
function saveBufferSettings(settings, limits) {
  normalBuffer = Object.fromEntries(Object.keys(limits).map(key => [key, settings[key]]));
}

function restoreVolume() {
  if (staging || disposed) {
    video.muted = true;
    video.volume = 0;
    if (!video.paused) video.pause();
    return;
  }
  video.volume = playerVolume;
  video.muted = playerVolume === 0;
}
for (const event of ["loadstart", "loadedmetadata", "canplay", "play", "playing"]) {
  video.addEventListener(event, restoreVolume);
}
video.addEventListener("volumechange", () => {
  if ((staging || disposed) && (!video.muted || video.volume !== 0)) restoreVolume();
});
const startButton = document.querySelector("button");
let source;
let hls;
let dash;
let error = "";
let lastCommand = 0;
let playRequest = 0;
let position = 0;
let pendingSeek;
let nativeHLS = false;
let disposed = false;

const maxFrameBytes = 512 * 1024;
let frameHandled = false;
let overlay, frameTimer, frameCallback;

function clearFrame() {
  if (!overlay) return;
  overlay.remove();
  overlay = undefined;
  clearTimeout(frameTimer);
  if (frameCallback !== undefined) video.cancelVideoFrameCallback(frameCallback);
}

function presentFrame(frame) {
  // A poll may be retried after the page already handled it.
  if (frameHandled || disposed || error || video.error) return;
  frameHandled = true;
  if (video.readyState >= HTMLMediaElement.HAVE_CURRENT_DATA && video.videoWidth && video.videoHeight) return;
  overlay = document.createElement("img");
  overlay.id = "episode-frame";
  overlay.alt = "";
  overlay.onerror = clearFrame;
  overlay.src = "data:image/jpeg;base64," + frame;
  video.after(overlay);
  frameTimer = setTimeout(clearFrame, 8000);
  frameCallback = video.requestVideoFrameCallback?.(clearFrame);
}

if (!video.requestVideoFrameCallback) video.addEventListener("loadeddata", clearFrame);

function play() {
  if (staging || disposed || recoveringHLS || error) return;
  const request = ++playRequest;
  video.play().then(() => {
    if (request === playRequest) startButton.hidden = true;
  }).catch((reason) => {
    if (request === playRequest && reason.name === "NotAllowedError") {
      startButton.hidden = false;
    }
  });
}

startButton.addEventListener("click", () => {
  if (staging || disposed) return;
  wantsPlayback = true;
  play();
});

function localMediaRoot(url) {
  return url.protocol === "http:" && url.hostname === "127.0.0.1" && url.port &&
    /^\/gotube-(?:mkv\/[A-Z2-7]{26,}\/stream\.m3u8|live\/[A-Z2-7]{26,}\/stream(?:\.m3u8|\.mpd|\.mp4)?)$/.test(url.pathname) &&
    !url.search && !url.hash && !url.username && !url.password;
}

// Probe the exact profiles in the manifest, never infer a codec from a
// filename. Keep the player's own adaptive selection and network errors.
let rejectedCodec = "";
function unsupportedGroup(rows, kind, pattern) {
  const mse = window.MediaSource;
  if (!rows.length || typeof mse?.isTypeSupported !== "function") return false;
  try {
    return rows.every(row => {
      const codecs = String(row || "").split(",").map(s => s.trim());
      const matches = codecs.filter(c => pattern.test(c));
      if (!matches.length) return false;
      if (kind === "audio" && codecs.some(c => /^(mp4a|opus|flac)(\.|$)/i.test(c))) return false;
      if (kind === "video" && codecs.some(c => /^(avc[13]|av01|vp09)(\.|$)/i.test(c))) return false;
      return matches.every(codec => /^[a-z0-9.-]{1,80}$/i.test(codec) &&
        mse.isTypeSupported(kind + '/mp4; codecs="' + codec + '"') === false);
    });
  } catch { return false; }
}

function diagnoseCodecs(videoRows, audioRows) {
  if (unsupportedGroup(videoRows, "video", /^(hvc1|hev1)(\.|$)/i)) return "hevc-unsupported";
  if (unsupportedGroup(audioRows, "audio", /^(ac-3|ec-3)$/i)) return "dolby-unsupported";
  return "";
}

function dashCodecs(manifest) {
  const video = [], audio = [];
  for (const period of manifest?.Period || []) {
    for (const set of period.AdaptationSet || []) {
      for (const rep of set.Representation || []) {
        const kind = set.contentType || (rep.mimeType || set.mimeType || "").split("/")[0];
        if (kind === "audio" || kind === "video")
          (kind === "video" ? video : audio).push(rep.codecs || set.codecs);
      }
    }
  }
  return diagnoseCodecs(video, audio);
}

// dash.js 5.0.3, media player only. The app owns subtitles, playback
// position, and selection. Never send WebView credentials to an MPD child.
function startDASH() {
  if (!window.dashjs?.MediaPlayer || !window.MediaSource) {
    fail("dash-unavailable");
    return;
  }
  dash = window.dashjs.MediaPlayer().create();
  dash.initialize(video, null, false);
  if (staging) {
    const { buffer } = dash.getSettings().streaming;
    const limits = { bufferTimeDefault: stageSeconds, bufferTimeAtTopQuality: stageSeconds,
      bufferTimeAtTopQualityLongForm: stageSeconds };
    saveBufferSettings(buffer, limits);
    dash.updateSettings({ streaming: { buffer: limits } });
  }
  dash.updateSettings({ streaming: {
    text: { defaultEnabled: false },
    lastBitrateCachingInfo: { enabled: false },
    lastMediaSettingsCachingInfo: { enabled: false }
  }});
  dash.addRequestInterceptor(async request => {
    const url = new URL(request.url, source);
    const relay = localMediaRoot(source) && url.origin === source.origin &&
      url.pathname.startsWith(new URL(".", source).pathname) && !url.search && !url.hash;
    if ((localMediaRoot(source) ? !relay : url.protocol !== "https:") || url.username || url.password)
      throw new Error("Invalid DASH resource");
    request.credentials = "omit";
    return request;
  });
  const events = window.dashjs.MediaPlayer.events;
  dash.on(events.MANIFEST_LOADED, event => {
    try { rejectedCodec = dashCodecs(event.data); } catch { rejectedCodec = ""; }
  });
  dash.on(events.ERROR, event => {
    if (disposed || error) return;
    // dash.js 5.0.3: no playable streams / MediaSource type unsupported.
    const incompatible = [32, 35].includes(event?.error?.code);
    fail((incompatible && rejectedCodec) || "dash-error");
  });
  dash.attachSource(source.href);
}

function release() {
  if (disposed) return;
  clearFrame();
  disposed = true;
  wantsPlayback = false;
  ++playRequest;
  startButton.hidden = true;
  restoreVolume();
  try { dash?.reset(); } catch {}
  try { hls?.destroy(); } catch {}
  video.removeAttribute("src");
  video.load();
}
window.addEventListener("pagehide", release, { once: true });

function fail(reason) {
  clearFrame();
  error ||= reason;
  if (staging) release();
}

// Keep the buffered ranges attached. Native preload is a browser hint.
function limitStage() {
  if (!staging || disposed || dash || stageFull ||
      bufferedPosition() < (video.currentTime + stageSeconds) * 1000) return;
  stageFull = true;
  if (hls) hls.pauseBuffering();
  else video.preload = "metadata";
}
video.addEventListener("progress", limitStage);

function promote() {
  video.preload = "auto";
  if (hls) {
    Object.assign(hls.config, normalBuffer);
    if (stageFull) hls.resumeBuffering();
  } else if (dash) {
    dash.updateSettings({ streaming: { buffer: normalBuffer } });
  }
  staging = false;
  restoreVolume();
  applyPendingSeek();
}

let recoveredHLS = false;
let recoveringHLS = false;
let wantsPlayback = false;

function applyPendingSeek() {
  if (disposed || staging || recoveringHLS || pendingSeek === undefined ||
      !Number.isFinite(video.duration)) return;
  video.currentTime = Math.min(video.duration, pendingSeek);
  pendingSeek = undefined;
}
video.addEventListener("durationchange", applyPendingSeek);

function recoverHLS() {
  if (recoveringHLS) return true;
  if (!hls || recoveredHLS || error || !hls.recoverMediaError) return false;
  recoveredHLS = recoveringHLS = true;
  ++playRequest;
  if (Number.isFinite(video.duration)) pendingSeek ??= video.currentTime;
  video.defaultPlaybackRate = video.playbackRate;
  const restored = () => {
    if (disposed || error) return;
    recoveringHLS = false;
    restoreVolume();
    video.playbackRate = video.defaultPlaybackRate;
    applyPendingSeek();
    if (wantsPlayback) play();
  };
  video.addEventListener("loadedmetadata", restored, { once: true });
  try {
    // hls.js reattaches the media element at its saved currentTime.
    hls.recoverMediaError();
    setTimeout(() => {
      if (!disposed && recoveringHLS) {
        video.removeEventListener("loadedmetadata", restored);
        recoveringHLS = false;
        fail("decode-error");
      }
    }, 8000);
    return true;
  } catch {
    video.removeEventListener("loadedmetadata", restored);
    recoveringHLS = false;
    return false;
  }
}

function startHLS() {
  if (!window.Hls?.isSupported()) {
    if (source.protocol === "https:" && video.canPlayType("application/vnd.apple.mpegurl")) {
      nativeHLS = true;
      video.src = source.href;
      return;
    }
    fail("hls-unavailable");
    return;
  }
  video.removeAttribute("src");
  video.load();
  hls = new Hls({
    enableWorker: false,
    emeEnabled: false,
    // Keep subtitle rendering in GoTube and expose alternate audio via Hls.
    subtitleStreamController: undefined,
    subtitleTrackController: undefined,
    timelineController: undefined,
    interstitialsController: undefined,
    contentSteeringController: undefined,
    xhrSetup(xhr, address) {
      const url = new URL(address);
      const local = localMediaRoot(source) && url.origin === source.origin &&
        url.pathname.startsWith(new URL(".", source).pathname) && !url.search && !url.hash;
      if ((localMediaRoot(source) ? !local : url.protocol !== "https:") || url.username || url.password) {
        throw new Error("Invalid media resource");
      }
      xhr.withCredentials = false;
    },
  });
  if (staging) {
    const limits = { maxBufferLength: stageSeconds, maxMaxBufferLength: stageSeconds,
      maxBufferSize: 12 * 1024 * 1024 };
    saveBufferSettings(hls.config, limits);
    Object.assign(hls.config, limits);
    hls.on(Hls.Events.FRAG_BUFFERED, limitStage);
  }
  // One restart after the library exhausts its own segment retries. Wait
  // until its fatal-error handler has stopped loading before restarting.
  let restarted = false;
  hls.on(Hls.Events.MANIFEST_LOADED, (_, data) => {
    const rows = data.levels.map(level => level.attrs?.CODECS);
    rejectedCodec = diagnoseCodecs(rows, rows);
  });
  hls.on(Hls.Events.ERROR, (_, data) => {
    if (disposed || error || !data.fatal) return;
    const status = data.response?.code;
    const detail = Hls.ErrorDetails;
    if (data.details && data.details === detail.MANIFEST_INCOMPATIBLE_CODECS_ERROR) {
      fail(rejectedCodec || "codecs-unsupported");
      return;
    }
    if (staging) {
      fail(data.type === Hls.ErrorTypes.MEDIA_ERROR ? "decode-error" : "hls-error");
      return;
    }
    if (!restarted && data.type === Hls.ErrorTypes.NETWORK_ERROR &&
        (!status || status === 408 || status === 429 || status >= 500) &&
        [detail.FRAG_LOAD_ERROR, detail.FRAG_LOAD_TIMEOUT, detail.LEVEL_LOAD_ERROR,
         detail.LEVEL_LOAD_TIMEOUT, detail.AUDIO_TRACK_LOAD_ERROR, detail.AUDIO_TRACK_LOAD_TIMEOUT].includes(data.details)) {
      restarted = true;
      setTimeout(() => {
        if (disposed || error || recoveringHLS) return;
        try {
          hls.startLoad(Number.isFinite(video.duration) ? video.currentTime : -1);
        } catch { fail("hls-error"); }
      }, 1000);
      return;
    }
    if (data.type === Hls.ErrorTypes.MEDIA_ERROR) {
      if (!recoverHLS()) fail("decode-error");
    } else fail("hls-error");
  });
  hls.loadSource(source.href);
  if (!disposed) hls.attachMedia(video);
}

video.addEventListener("error", () => {
  clearFrame();
  if (disposed || error) return;
  if (video.error?.code === MediaError.MEDIA_ERR_DECODE) {
    if (staging || !recoverHLS()) fail(rejectedCodec || "decode-error");
    return;
  }
  if (!dash && !hls && !nativeHLS && source && video.error?.code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED &&
      !/\.(mp4|mkv|webm|mov|m4v)$/i.test(source.pathname)) {
    // Some endpoints serve an HLS manifest without a file extension.
    try { startHLS(); } catch { fail("hls-error"); }
  } else if (video.error) {
    fail(video.error.code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED ? "unsupported-source" : "media-error");
  }
});

// Only expose the language/label and the selected flag to the native menu.
let reportedAudio = [];
function audioLabel(track) {
  return String(track.name || track.label || track.labels?.[0]?.text ||
    track.lang || track.language || "").trim().slice(0, 64);
}

function audioChoices(select) {
  try {
    const useHls = hls?.audioTracks?.length > 1;
    const tracks = dash ? dash.getTracksFor("audio") : useHls ? hls.audioTracks : video.audioTracks;
    if (!tracks || tracks.length < 2) return reportedAudio = [];
    const count = Math.min(32, tracks.length);
    // A playlist switch can reorder the group between WebView polls. Apply
    // the last reported choice only if the replacement is unambiguous.
    const keys = Array.from({ length: count }, (_, i) =>
      JSON.stringify([audioLabel(tracks[i]), tracks[i].lang || tracks[i].language || ""]));
    if (Number.isInteger(select) && select >= 0 && select < reportedAudio.length) {
      const key = reportedAudio[select];
      if (keys[select] !== key) {
        const index = keys.indexOf(key);
        select = index >= 0 && index === keys.lastIndexOf(key) ? index : -1;
      }
    } else select = -1;
    reportedAudio = keys;
    if (select >= 0) {
      if (dash) dash.setCurrentTrack(tracks[select]);
      else if (useHls) hls.audioTrack = select;
      else {
        tracks[select].enabled = true;
        for (let i = 0; i < count; i++) if (i !== select) tracks[i].enabled = false;
      }
    }
    const current = dash?.getCurrentTrackFor("audio");
    return Array.from({ length: count }, (_, i) => ({
      label: audioLabel(tracks[i]),
      selected: dash ? current === tracks[i] || (current?.id != null ?
        current.id === tracks[i].id : current?.index != null && current.index === tracks[i].index) :
        useHls ? hls.audioTrack === i : !!tracks[i].enabled,
    }));
  } catch {
    reportedAudio = [];
    return [];
  }
}

const pictureLayer = document.getElementById("picture");
let pictureFrame;
function layoutPicture() {
  if (!pictureFrame) return;
  const { W, H, Parts } = pictureFrame;
  const w = video.clientWidth, h = video.clientHeight;
  const vw = video.videoWidth || W, vh = video.videoHeight || H;
  // Center the disc frame over the contained video, including cropped bars.
  const scale = Math.min(w / vw, h / vh) * Math.max(vw / W, vh / H);
  const left = (w - W * scale) / 2, top = (h - H * scale) / 2;
  let up = 0, down = 0;
  for (const p of Parts) {
    if (p.Y + p.H / 2 > H / 2) up = Math.max(up, top + (p.Y + p.H) * scale - h);
    else down = Math.max(down, -top - p.Y * scale);
  }
  Parts.forEach((p, i) => {
    const style = pictureLayer.children[i].style;
    style.width = p.W * scale + "px";
    style.height = p.H * scale + "px";
    style.left = Math.max(0, Math.min(left + p.X * scale, w - p.W * scale)) + "px";
    style.top = top + p.Y * scale + (p.Y + p.H / 2 > H / 2 ? -up : down) + "px";
  });
}
window.addEventListener("resize", layoutPicture);
video.addEventListener("resize", layoutPicture);

function updatePicture(picture) {
  pictureFrame = picture?.Parts?.length ? picture : null;
  pictureLayer.replaceChildren();
  if (!pictureFrame) return;
  for (const p of pictureFrame.Parts) {
    const img = new Image();
    img.src = "data:image/png;base64," + p.PNG;
    pictureLayer.append(img);
  }
  layoutPicture();
}

// Only the contiguous range at the playback head counts. A prefetched
// fragment beyond a gap must not keep a stalled stream alive indefinitely.
function bufferedPosition() {
  const t = video.currentTime;
  const ranges = video.buffered;
  for (let i = 0; i < (ranges?.length || 0); i++) {
    if (ranges.start(i) <= t + 0.05 && t <= ranges.end(i))
      return Math.round(ranges.end(i) * 1000);
  }
  return Math.round(t * 1000);
}

window.moonPlayer = ({ source: address, commands = [], caption, picture, frame, staging: staged = false }) => {
  // A WebView owns one source. Promotion reuses its engine and command IDs.
  if (frame && !staged) presentFrame(frame);
  if (!source && !disposed && staged) {
    staging = true;
    video.autoplay = false;
    video.preload = "auto";
    startButton.hidden = true;
    // Sparse native ranges may never reach the contiguous target.
    setTimeout(() => {
      if (staging && !disposed && !hls && !dash) video.preload = "metadata";
    }, 12000);
  }
  const promoting = staging && !staged && !disposed;
  if (staging) restoreVolume();
  // Apply the final volume before attaching media or starting playback.
  for (const { id, name, value } of commands) {
    if (name === "volume" && id > lastCommand && Number.isFinite(value)) {
      playerVolume = Math.max(0, Math.min(1, value));
      restoreVolume();
    }
  }
  if (picture !== undefined) updatePicture(picture);
  const label = document.getElementById("caption");
  if (label.textContent !== caption) label.textContent = caption || "";
  if (promoting) {
    try { promote(); } catch {
      fail(hls ? "hls-error" : "dash-error");
    }
  }
  if (!source && !error && !disposed) {
    try {
      source = new URL(address);
      if ((!localMediaRoot(source) && source.protocol !== "https:") || source.username || source.password) throw new Error();
      if (/\.mpd$/i.test(source.pathname) || /\.mpd(?:$|[&#])/i.test(source.search)) {
        startDASH();
      } else if (/\.m3u8$/i.test(source.pathname) || /\.m3u8(?:$|[&#])/i.test(source.search)) {
        startHLS();
      } else {
        video.src = source.href;
      }
    } catch {
      fail("invalid-url");
    }
  }

  for (const { id, name, value } of commands) {
    if (disposed || id <= lastCommand) continue;
    lastCommand = id;
    switch (name) {
      case "play":
        wantsPlayback = true;
        if (!promoting) play();
        break;
      case "pause":
        wantsPlayback = false;
        ++playRequest;
        startButton.hidden = true;
        video.pause();
        break;
      case "seek":
        if (Number.isFinite(value)) {
          pendingSeek = value;
          applyPendingSeek();
        }
        break;
      case "rate": video.defaultPlaybackRate = video.playbackRate = value; break;
      case "audio": audioChoices(value); break;
    }
  }

  if (staging && !disposed) {
    restoreVolume();
    limitStage();
  }
  if (promoting && wantsPlayback) play();
  if (!video.seeking && !recoveringHLS) position = video.currentTime;
  return JSON.stringify({
    audio: disposed ? [] : audioChoices(),
    buffering: !staging && wantsPlayback && !recoveringHLS && !video.paused && !video.ended &&
      !video.seeking && video.readyState < HTMLMediaElement.HAVE_FUTURE_DATA,
    bufferedPosition: disposed ? 0 : bufferedPosition(),
    ready: !disposed && video.readyState >= HTMLMediaElement.HAVE_METADATA,
    playing: !disposed && !staging && !video.paused && !video.ended,
    ended: video.ended,
    position,
    duration: Number.isFinite(video.duration) ? video.duration : 0,
    error,
  });
};

window.moonPlayer.captureFrame = () => {
  const { videoWidth: w, videoHeight: h } = video;
  if (disposed || !w || !h || video.readyState < HTMLMediaElement.HAVE_CURRENT_DATA) return null;
  try {
    const scale = Math.min(1, 960 / Math.max(w, h));
    const canvas = document.createElement("canvas");
    canvas.width = Math.max(1, Math.round(w * scale));
    canvas.height = Math.max(1, Math.round(h * scale));
    canvas.getContext("2d").drawImage(video, 0, 0, canvas.width, canvas.height);
    const prefix = "data:image/jpeg;base64,";
    const url = canvas.toDataURL("image/jpeg", 0.8);
    if (!url.startsWith(prefix)) return null;
    const data = url.slice(prefix.length);
    const padding = data.endsWith("==") ? 2 : data.endsWith("=") ? 1 : 0;
    return data && data.length / 4 * 3 - padding <= maxFrameBytes ? data : null;
  } catch {
    // Cross-origin media can play even when canvas readback is forbidden.
    return null;
  }
};
