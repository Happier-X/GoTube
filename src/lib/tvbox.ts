export type BoxKind =
  | 'cms'
  | 'xml'
  | 't4'
  | 'js'
  | 'drpy'
  | 'jar'
  | 'live'
  | 'unknown';
export type PhoneRule = {
  // The original jar field is the pinned artifact URL for all Android engines.
  engine?: 'drpy' | 'js';
  jar: string;
  spider: string;
  siteKey: string;
  ext: string;
};
export type PhoneInspection =
  | { sha256: string; suggestedHosts?: string[]; nativeGuard?: true }
  | { error: string; retryOnDevice?: boolean };
export type PhoneApproval = {
  sha256: string;
  hosts: string[];
  devicePin?: true;
};
export type PhoneSpider = PhoneRule & PhoneApproval;
export type BoxParseRule = {
  name?: string;
  type: 1;
  url: string;
  flags?: string[];
  headers?: Record<string, string>;
};
export const phoneApi = 'https://mobile.tvbox.invalid/';
// Internal identifier only. This subscription never makes a network request.
export const localBox = 'local:legacy';
export const pastedBox = (url: string) =>
  /^local:paste:[a-f0-9]{64}$/.test(url);

export type BoxRow = {
  key: string;
  reuse?: { key: string; name: string; disabled: boolean };
  name: string;
  kind: BoxKind;
  url: string;
  ua?: string;
  epg?: string;
  reason?: string;
  rule?: string;
  phone?: PhoneRule;
};
export type BoxPreview = {
  folders: { name: string; url: string }[];
  rows: BoxRow[];
  parses?: BoxParseRule[];
};
export type BoxSubscription = {
  url: string;
  name?: string;
  ua?: string;
  playlist?: string;
  keys: string[];
  auto: boolean;
  checked: string;
  problem?: string;
  android?: Record<string, PhoneSpider>;
  parses?: BoxParseRule[];
};
export const boxNames: Record<BoxKind, string> = {
  cms: 'CMS',
  xml: 'XML',
  t4: 'T4',
  js: 'JS',
  drpy: 'DRPY',
  jar: 'Spider JAR',
  live: '直播',
  unknown: '未知',
};

// TVBox plugins and T4 return episode identifiers that must be resolved before playback.
export function isDeferredTVBoxSource(source?: string) {
  return /^tb_(t4|js|drpy|jar)_[a-f0-9]{20}$/.test(source || '');
}

// Android 1.9.64 expects the old path in episode lists. Both formats use the TVBox resolver.
export function tvboxPlayPath(raw: string) {
  if (!/^\/api\/(?:tvbox|source-script)\/play\?/.test(raw)) return null;
  const query = new URLSearchParams(raw.slice(raw.indexOf('?') + 1));
  query.set('format', 'json');
  return '/api/tvbox/play?' + query;
}
