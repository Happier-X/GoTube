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
  jar: string;
  spider: string;
  siteKey: string;
  ext: string;
};
export type PhoneApproval = { sha256: string; hosts: string[] };
export type PhoneSpider = PhoneRule & PhoneApproval;
export const phoneApi = 'https://mobile.tvbox.invalid/';

export type BoxRow = {
  key: string;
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
};
export type BoxSubscription = {
  url: string;
  keys: string[];
  auto: boolean;
  checked: string;
  problem?: string;
  android?: Record<string, PhoneSpider>;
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
