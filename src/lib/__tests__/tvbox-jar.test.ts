/** @jest-environment node */
import { createHash } from 'crypto';
import { ReadableStream } from 'node:stream/web';

import { inspectPhonePlugins, streamBoxPreview } from '../server/box-plugin';
import type { BoxRow } from '../tvbox';
import { checkPhoneJar } from '../tvbox-jar';

// Minimal stored ZIP directory. No executable DEX is needed for this check.
function archive(name: string) {
  const label = Buffer.from(name);
  const size = 112;
  const start = 30 + label.length + size;
  const end = start + 46 + label.length;
  const bytes = new ArrayBuffer(end + 22);
  const data = Buffer.from(bytes);
  data.writeUInt32LE(0x04034b50, 0);
  data.writeUInt32LE(size, 18);
  data.writeUInt32LE(size, 22);
  data.writeUInt16LE(label.length, 26);
  label.copy(data, 30);
  data.writeUInt32LE(0x02014b50, start);
  data.writeUInt32LE(size, start + 20);
  data.writeUInt32LE(size, start + 24);
  data.writeUInt16LE(label.length, start + 28);
  label.copy(data, start + 46);
  data.writeUInt32LE(0x06054b50, end);
  data.writeUInt16LE(1, end + 8);
  data.writeUInt16LE(1, end + 10);
  data.writeUInt32LE(end - start, end + 12);
  data.writeUInt32LE(start, end + 16);
  return { bytes, data, start };
}
it('requires a root Android DEX rather than a JVM class or secondary DEX', () => {
  expect(() => checkPhoneJar(archive('classes.dex').bytes)).not.toThrow();
  for (const name of ['Spider.class', 'classes2.dex', 'res/classes.dex']) {
    expect(() => checkPhoneJar(archive(name).bytes)).toThrow(
      '缺少 classes.dex'
    );
  }
});
it('rejects truncated, encrypted, oversized and conflicting ZIP entries', () => {
  const { bytes, data, start } = archive('classes.dex');
  expect(() => checkPhoneJar(bytes.slice(0, -1))).toThrow();
  data.writeUInt16LE(1, start + 8);
  expect(() => checkPhoneJar(bytes)).toThrow();
  data.writeUInt16LE(0, start + 8);
  data.writeUInt32LE(25 * 1024 * 1024, start + 24);
  expect(() => checkPhoneJar(bytes)).toThrow('24 MiB');
  data.writeUInt32LE(112, start + 24);
  data[30] = 0;
  expect(() => checkPhoneJar(bytes)).toThrow();
});

jest.mock('@/lib/server/ssrf', () => ({
  isPrivateIP: (host: string) => host === '127.0.0.1',
  validateProxyUrlServerSide: async () => true,
}));
const jar = 'https://cdn.example/art.jpg';
function phoneRow(key: string, url = jar): BoxRow {
  return {
    key,
    name: key,
    kind: 'jar',
    url: '',
    phone: { jar: url, siteKey: key, spider: 'Example', ext: '' },
  };
}
function response(bytes: Uint8Array, status = 200) {
  return {
    ok: status === 200,
    status,
    headers: { get: () => null },
    body: new ReadableStream({
      start(controller) {
        controller.enqueue(bytes.subarray(0, 12));
        controller.enqueue(bytes.subarray(12));
        controller.close();
      },
    }),
  };
}
describe('Android plugin inspection', () => {
  const original = global.fetch;
  beforeEach(() => {
    global.fetch = jest.fn();
  });
  afterEach(() => {
    global.fetch = original;
  });
  it('inspects a pinned script as text and only suggests domains', async () => {
    const url = 'https://cdn.example/demo.js';
    const row = phoneRow('demo', url);
    row.kind = 'drpy';
    row.phone = { ...row.phone!, engine: 'drpy', spider: 'drpy' };
    const data = Buffer.from(
      "throw Error(); var rule={host:'https://media.example',pic:'https://127.0.0.1'};"
    );
    (global.fetch as jest.Mock).mockResolvedValueOnce(response(data));
    const result = await inspectPhonePlugins({ folders: [], rows: [row] });
    expect(result[url]).toEqual({
      sha256: createHash('sha256').update(data).digest('hex'),
      suggestedHosts: ['media.example'],
    });
    expect(row.phone).not.toHaveProperty('hosts');
  });
  it('measures the actual binary once per address regardless of suffix, and never uses a feed-supplied digest', async () => {
    const { data } = archive('classes.dex');
    const fetchMock = global.fetch as jest.Mock;
    fetchMock.mockResolvedValueOnce(response(data));
    const result = await inspectPhonePlugins({
      folders: [],
      rows: [phoneRow('a'), phoneRow('b')],
    });
    expect(result[jar]).toEqual({
      sha256: createHash('sha256').update(data).digest('hex'),
    });
    expect(fetchMock).toHaveBeenCalledTimes(1);
    expect(fetchMock).toHaveBeenCalledWith(
      jar,
      expect.objectContaining({ redirect: 'manual', cache: 'no-store' })
    );
  });
  it('allows device download on network failure only', async () => {
    (global.fetch as jest.Mock).mockRejectedValueOnce(new TypeError('timeout'));
    const result = await inspectPhonePlugins({
      folders: [],
      rows: [phoneRow('a')],
    });
    expect(result[jar]).toMatchObject({ retryOnDevice: true });
  });
  it('rejects redirects, oversized streams, non-DEX archives and non-public addresses', async () => {
    const call = global.fetch as jest.Mock;
    const preview = { folders: [], rows: [phoneRow('a')] };
    call
      .mockResolvedValueOnce(response(Buffer.alloc(0), 302))
      .mockResolvedValueOnce(response(Buffer.alloc(8 * 1024 * 1024 + 1)))
      .mockResolvedValueOnce(response(archive('res/classes.dex').data));
    for (let i = 0; i < 3; i++) {
      const result = (await inspectPhonePlugins(preview))[jar];
      expect(result).toHaveProperty('error');
      expect(result).not.toHaveProperty('retryOnDevice');
    }
    for (const url of [
      'http://cdn.example/plugin.jar',
      'https://127.0.0.1/x',
      'https://cdn.example/file?key=v',
    ])
      expect(
        (
          await inspectPhonePlugins({ folders: [], rows: [phoneRow('a', url)] })
        )[url]
      ).toHaveProperty('error');
    expect(call).toHaveBeenCalledTimes(3);
  });
  it('bounds automatic work and only retries a plugin in this preview', async () => {
    const rows = ['a', 'b', 'c', 'd'].map((key) => phoneRow(key, jar + key));
    const preview = { folders: [], rows };
    (global.fetch as jest.Mock).mockImplementation(async () =>
      response(archive('classes.dex').data)
    );
    expect(Object.keys(await inspectPhonePlugins(preview))).toHaveLength(3);
    expect(Object.keys(await inspectPhonePlugins(preview, 'd'))).toEqual([
      jar + 'd',
    ]);
    await expect(
      inspectPhonePlugins(preview, 'https://other.example/file')
    ).rejects.toThrow();
    expect(global.fetch).toHaveBeenCalledTimes(4);
  });
});

it('streams the list before downloads finish and reports the fastest plugin first', async () => {
  const { runInThisContext } =
    jest.requireActual<typeof import('node:vm')>('node:vm');
  Object.assign(
    global,
    runInThisContext('({ReadableStream,Response,TextEncoder})')
  );
  const previous = global.fetch;
  let finish!: (value: ReturnType<typeof response>) => void;
  const slow = new Promise<ReturnType<typeof response>>((resolve) => {
    finish = resolve;
  });
  global.fetch = jest
    .fn()
    .mockReturnValueOnce(slow)
    .mockResolvedValueOnce(response(archive('classes.dex').data));
  try {
    const other = jar + '2';
    const res = streamBoxPreview(
      {
        folders: [],
        rows: [phoneRow('a'), phoneRow('b', other), phoneRow('c', other)],
      },
      'version'
    );
    const reader = res.body!.getReader();
    const read = async () =>
      JSON.parse(new TextDecoder().decode((await reader.read()).value));
    expect(await read()).toMatchObject({
      version: 'version',
      pending: [jar, other],
    });
    expect((await read()).jar).toBe(other);
    finish(response(Buffer.alloc(0)));
    expect(await read()).toMatchObject({
      jar,
      inspection: { error: expect.any(String) },
    });
    expect((await reader.read()).done).toBe(true);
    expect(global.fetch).toHaveBeenCalledTimes(2);
  } finally {
    global.fetch = previous;
  }
});

it('streams additional plugins without exceeding three active downloads', async () => {
  const { runInThisContext } =
    jest.requireActual<typeof import('node:vm')>('node:vm');
  Object.assign(
    global,
    runInThisContext('({ReadableStream,Response,TextEncoder})')
  );
  const original = global.fetch;
  const rows = ['a', 'b', 'c', 'd', 'e'].map((key) => phoneRow(key, jar + key));
  let active = 0,
    high = 0;
  const call = jest.fn().mockImplementation(async () => {
    active++;
    high = Math.max(high, active);
    await Promise.resolve();
    active--;
    return response(archive('classes.dex').data);
  });
  global.fetch = call;
  try {
    const res = streamBoxPreview({ folders: [], rows }, 'p');
    const [snapshot, ...results] = (await res.text())
      .trim()
      .split('\n')
      .map((line) => JSON.parse(line));
    expect(snapshot.pending).toEqual(rows.map((row) => row.phone!.jar));
    expect(results).toHaveLength(5);
    expect(results.every((row) => row.inspection.sha256)).toBe(true);
    expect(high).toBe(3);
  } finally {
    global.fetch = original;
  }
});

it('cancels active plugin downloads without starting queued ones', async () => {
  const { runInThisContext } =
    jest.requireActual<typeof import('node:vm')>('node:vm');
  Object.assign(
    global,
    runInThisContext('({ReadableStream,Response,TextEncoder})')
  );
  const original = global.fetch;
  const signals: AbortSignal[] = [];
  global.fetch = jest.fn().mockImplementation(
    (_url, { signal }) =>
      new Promise((_, reject) => {
        signals.push(signal);
        signal.addEventListener('abort', () => reject(new Error('cancelled')), {
          once: true,
        });
      })
  );
  try {
    const rows = ['a', 'b', 'c', 'd'].map((k) => phoneRow(k, jar + k));
    const reader = streamBoxPreview(
      { folders: [], rows },
      'v'
    ).body!.getReader();
    await reader.read();
    expect(signals).toHaveLength(3);
    await reader.cancel();
    expect(signals.every((s) => s.aborted)).toBe(true);
    expect(global.fetch).toHaveBeenCalledTimes(3);
  } finally {
    global.fetch = original;
  }
});

it('requires both the guarded asset and a native library for the compatibility warning', () => {
  function bundle(...names: string[]) {
    const locals: Buffer[] = [],
      directory: Buffer[] = [];
    let offset = 0;
    for (const name of ['classes.dex', ...names]) {
      const { data, start } = archive(name);
      const record = data.subarray(start, data.length - 22);
      record.writeUInt32LE(offset, 42);
      locals.push(data.subarray(0, start));
      directory.push(record);
      offset += start;
    }
    const tail = Buffer.alloc(22);
    tail.writeUInt32LE(0x06054b50, 0);
    tail.writeUInt16LE(directory.length, 8);
    tail.writeUInt16LE(directory.length, 10);
    tail.writeUInt32LE(Buffer.concat(directory).length, 12);
    tail.writeUInt32LE(offset, 16);
    return Uint8Array.from(Buffer.concat([...locals, ...directory, tail]))
      .buffer;
  }
  expect(
    checkPhoneJar(bundle('assets/a.guard', 'assets/arm64.so')).nativeGuard
  ).toBe(true);
  expect(checkPhoneJar(bundle('assets/optional.so')).nativeGuard).toBe(false);
  expect(checkPhoneJar(bundle('assets/a.guard')).nativeGuard).toBe(false);
});
