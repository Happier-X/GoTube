import { readFile } from 'node:fs/promises';
import { pathToFileURL } from 'node:url';
import assert from 'node:assert/strict';

export async function verify(endpoint, request = fetch) {
  const call = async (params) => {
    const url = new URL(endpoint);
    url.search = new URLSearchParams(params);
    const response = await request(url, {
      redirect: 'error',
      signal: AbortSignal.timeout(8000),
    });
    assert.equal(response.status, 200);
    return response.json();
  };
  const search = await call({
    do: 'search',
    key: '心诉',
    pg: '1',
    quick: 'false',
  });
  assert.equal(search.list[0].vod_name, '心诉');
  const detail = await call({ do: 'detail', ids: search.list[0].vod_id });
  const row = detail.list[0];
  assert.equal(row.vod_play_url, '第4集$episode4');
  const play = await call({
    do: 'player',
    flag: row.vod_play_from,
    id: 'episode4',
  });
  assert.equal(play.url, 'https://video.example/4.mp4');
}

if (
  process.argv[1] &&
  import.meta.url === pathToFileURL(process.argv[1]).href
) {
  const map = JSON.parse(
    await readFile(new URL('./private/runtimes.json', import.meta.url), 'utf8')
  );
  const endpoint = map.tb_jar_00000000000000000001;
  if (!endpoint) throw Error('Only run this probe with the offline fixture');
  try {
    await verify(endpoint);
    console.log('GUARD_JNI_SMOKE_OK');
  } catch {
    console.error('Guard fixture unavailable or returned an unexpected reply');
    process.exitCode = 1;
  }
}
