import { createHash, randomBytes } from 'node:crypto';
import { mkdir, readFile, stat, writeFile } from 'node:fs/promises';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { join } from 'node:path';

// Only consume a single subscription's existing administrator approvals.
// Never copy the GoTube config, server credentials or download links into the APK.
export function prepare(subscription, bytes, port = 9978) {
  if (!Number.isInteger(port) || port < 1024 || port > 65535)
    throw Error('Invalid port');
  if (bytes.length > 8 * 1024 * 1024 || bytes.readUInt32LE(0) !== 0x04034b50)
    throw Error('Expected a reviewed Android JAR');
  const sha256 = createHash('sha256').update(bytes).digest('hex');
  const token = randomBytes(24).toString('hex');
  const sites = {};
  const endpoints = {};
  for (const key of subscription.keys) {
    if (!/^tb_jar_[0-9a-f]{20}$/.test(key)) continue;
    const pin = subscription.android?.[key];
    if (
      !pin ||
      pin.engine ||
      pin.devicePin ||
      pin.sha256 !== sha256 ||
      typeof pin.spider !== 'string' ||
      !/^[A-Za-z_][A-Za-z0-9_]{0,90}Guard$/.test(pin.spider)
    )
      continue;
    const { siteKey, spider, ext } = pin;
    if (
      typeof siteKey !== 'string' ||
      !siteKey ||
      siteKey.length > 256 ||
      typeof ext !== 'string' ||
      ext.length > 4096
    )
      throw Error('Invalid site configuration');
    sites[key] = { siteKey, spider, ext };
    endpoints[key] = `http://127.0.0.1:${port}/${token}/${key}`;
  }
  if (!Object.keys(sites).length)
    throw Error('No approved Guard entries match this JAR fingerprint');
  return { config: { sha256, token, sites }, endpoints };
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  const [, , file, jar, port] = process.argv;
  if (!file || !jar)
    throw Error(
      'Usage: node prepare.mjs subscription.json provider.jar [port]'
    );
  if ((await stat(jar)).size > 8 * 1024 * 1024) throw Error('Oversized JAR');
  const bytes = await readFile(jar);
  const result = prepare(
    JSON.parse(await readFile(file, 'utf8')),
    bytes,
    port ? Number(port) : undefined
  );
  const dir = fileURLToPath(new URL('./private/', import.meta.url));
  await mkdir(join(dir, 'assets'), { recursive: true, mode: 0o700 });
  await writeFile(join(dir, 'assets/provider.jar'), bytes, { mode: 0o600 });
  await writeFile(
    join(dir, 'assets/sites.json'),
    JSON.stringify(result.config),
    { mode: 0o600 }
  );
  await writeFile(
    join(dir, 'runtimes.json'),
    JSON.stringify(result.endpoints),
    { mode: 0o600 }
  );
  console.log(
    Object.keys(result.endpoints).length,
    'Guard entries staged for the private host'
  );
}
