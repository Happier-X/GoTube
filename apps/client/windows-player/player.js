"use strict";

const video = document.querySelector("video");
const startButton = document.querySelector("button");
let source;
let hls;
let dash;
let error = "";
let lastCommand = 0;
let playRequest = 0;
let position = 0;

function play() {
  const request = ++playRequest;
  video.play().then(() => {
    if (request === playRequest) startButton.hidden = true;
  }).catch((reason) => {
    if (request === playRequest && reason.name === "NotAllowedError") {
      startButton.hidden = false;
    }
  });
}

startButton.addEventListener("click", play);

function localMediaRoot(url) {
  return url.protocol === "http:" && url.hostname === "127.0.0.1" && url.port &&
    /^\/gotube-(?:mkv\/[A-Z2-7]{26,}\/stream\.m3u8|live\/[A-Z2-7]{26,}\/stream(?:\.m3u8)?)$/.test(url.pathname) &&
    !url.search && !url.hash && !url.username && !url.password;
}

// dash.js 5.0.3, media player only. The app owns subtitles, playback
// position, and selection. Never send WebView credentials to an MPD child.
function startDASH() {
  if (!window.dashjs?.MediaPlayer || !window.MediaSource) {
    error = "dash-unavailable";
    return;
  }
  dash = window.dashjs.MediaPlayer().create();
  dash.initialize(video, null, false);
  dash.updateSettings({ streaming: {
    text: { defaultEnabled: false },
    lastBitrateCachingInfo: { enabled: false },
    lastMediaSettingsCachingInfo: { enabled: false }
  }});
  dash.addRequestInterceptor(async request => {
    const url = new URL(request.url, source);
    if (url.protocol !== "https:" || url.username || url.password)
      throw new Error("Invalid DASH resource");
    request.credentials = "omit";
    return request;
  });
  dash.on(window.dashjs.MediaPlayer.events.ERROR, () => { error = "dash-error"; });
  dash.attachSource(source.href);
}

window.addEventListener("pagehide", () => {
  dash?.reset();
  hls?.destroy();
}, { once: true });

function startHLS() {
  if (!window.Hls?.isSupported()) {
    error = "hls-unavailable";
    return;
  }
  video.removeAttribute("src");
  video.load();
  hls = new Hls({
    enableWorker: false,
    emeEnabled: false,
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
  hls.on(Hls.Events.ERROR, (_, data) => {
    if (data.fatal) error = "hls-error";
  });
  hls.loadSource(source.href);
  hls.attachMedia(video);
}

video.addEventListener("error", () => {
  if (!dash && !hls && source && !error && video.error?.code === MediaError.MEDIA_ERR_SRC_NOT_SUPPORTED &&
      !/\.mp4$/i.test(source.pathname)) {
    startHLS(); // Some endpoints serve an HLS manifest without a file extension.
  } else if (video.error) {
    error = error || "media-error";
  }
});

// Only expose the language/label and the selected flag to the native menu.
// WebView2 and the light HLS build may have no alternative audio support.
function audioChoices(select) {
  try {
    const useHls = hls?.audioTracks?.length > 1;
    const tracks = dash ? dash.getTracksFor("audio") : useHls ? hls.audioTracks : video.audioTracks;
    if (!tracks || tracks.length < 2) return [];
    const count = Math.min(32, tracks.length);
    if (Number.isInteger(select) && select >= 0 && select < count) {
      if (dash) dash.setCurrentTrack(tracks[select]);
      else if (useHls) hls.audioTrack = select;
      else {
        tracks[select].enabled = true;
        for (let i = 0; i < count; i++) if (i !== select) tracks[i].enabled = false;
      }
    }
    return Array.from({ length: count }, (_, i) => ({
      label: String(tracks[i].name || tracks[i].label || tracks[i].lang || tracks[i].language || "").slice(0, 64),
      selected: dash ? dash.getCurrentTrackFor("audio")?.index === tracks[i].index :
        useHls ? hls.audioTrack === i : !!tracks[i].enabled,
    }));
  } catch {
    return [];
  }
}

window.moonPlayer = ({ source: address, commands, caption }) => {
  const label = document.getElementById("caption");
  if (label.textContent !== caption) label.textContent = caption || "";
  if (!source && !error) {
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
      error = "invalid-url";
    }
  }

  for (const { id, name, value } of commands) {
    if (id <= lastCommand) continue;
    lastCommand = id;
    switch (name) {
      case "play": play(); break;
      case "pause":
        ++playRequest;
        startButton.hidden = true;
        video.pause();
        break;
      case "seek":
        if (Number.isFinite(video.duration)) video.currentTime = value;
        break;
      case "rate": video.playbackRate = value; break;
      case "audio": audioChoices(value); break;
    }
  }

  if (!video.seeking) position = video.currentTime;
  return JSON.stringify({
    audio: audioChoices(),
    ready: video.readyState >= HTMLMediaElement.HAVE_METADATA,
    playing: !video.paused && !video.ended,
    ended: video.ended,
    position,
    duration: Number.isFinite(video.duration) ? video.duration : 0,
    error,
  });
};
