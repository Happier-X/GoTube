import { readFile } from 'node:fs/promises';
import { pathToFileURL } from 'node:url';
import { readFileSync } from 'node:fs';

const input = JSON.parse(readFileSync(0, 'utf8'));
const {op, value, page, flag, siteKey, filters, engine, ext} = input;
const entry = process.argv[2];
const drpy = engine === 'drpy2';
const mod = await import(pathToFileURL(drpy ? input.interpreter : entry));
let api = mod.default ?? mod;
if (typeof api === 'function') {
  api = /^class\s/.test(String(api)) ? new api() : await api();
}
if (typeof api.__jsEvalReturn === 'function') api = await api.__jsEvalReturn();
if (drpy) {
  // Use the approved full interpreter's init API, never a subscription-supplied loader.
  const source = await readFile(entry, 'utf8');
  await api.init(source, siteKey, ext);
} else {
  await api.init?.(ext, siteKey);
}
const methods = {
  home: ['homeContent', [true]],
  homeVod: ['homeVideoContent', []],
  category: ['categoryContent', [value, page, true, filters]],
  detail: ['detailContent', [value]],
  search: ['searchContent', [value, false, page]],
  play: ['playerContent', [flag, value, []]],
};
const [alias, args] = methods[op];
const fn = typeof api[op] === 'function' ? api[op] : api[alias];
if (op === 'detail' && fn === api.detailContent) args[0] = [value];
let data = await fn.apply(api,args);
if (typeof data === 'string') {
  data = op === 'play' && data.startsWith('https://') ? {url:data} : JSON.parse(data);
}
process.stdout.write(JSON.stringify(data));
