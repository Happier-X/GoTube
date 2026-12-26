export type BoxKind =
  | 'cms'
  | 'xml'
  | 't4'
  | 'js'
  | 'drpy'
  | 'jar'
  | 'live'
  | 'unknown';
export type BoxRow = {
  key: string;
  name: string;
  kind: BoxKind;
  url: string;
  ua?: string;
  epg?: string;
  reason?: string;
  rule?: string;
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
