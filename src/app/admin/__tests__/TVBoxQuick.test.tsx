import { fireEvent, render, screen } from '@testing-library/react';

import { prepareSubscription } from '../tvbox-quick';
import TVBoxPanel from '../TVBoxPanel';

const url = 'https://feed.example/sub';
const original = global.fetch;
afterEach(() => {
  global.fetch = original;
});
const ok = (value: unknown) => ({ ok: true, json: async () => value });
it('adds a whole configuration in one step with optional name and UA', async () => {
  const text = '{"sites":[{"api":"https://video.example/api"}]}';
  const call = jest
    .fn()
    .mockResolvedValueOnce(
      ok({ version: 'v', rows: [{ key: 'movie' }], folders: [] })
    )
    .mockResolvedValueOnce(ok({}));
  global.fetch = call;
  render(<TVBoxPanel refresh={jest.fn()} />);
  const input = screen.getByLabelText('TVBox 订阅地址');
  expect(input.tagName).toBe('TEXTAREA');
  fireEvent.change(screen.getByLabelText('订阅名称'), {
    target: { value: ' 我的订阅 ' },
  });
  fireEvent.change(screen.getByLabelText('自定义 User-Agent'), {
    target: { value: 'Box/1' },
  });
  fireEvent.change(input, { target: { value: text } });
  fireEvent.click(screen.getByText('添加订阅'));
  await screen.findByText('已添加 1 个片源');
  expect(JSON.parse(call.mock.calls[0][1].body)).toMatchObject({
    action: 'preview',
    text,
    name: '我的订阅',
    ua: 'Box/1',
  });
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    action: 'import',
    text,
    keys: ['movie'],
    auto: false,
    ua: 'Box/1',
    name: '我的订阅',
  });
  expect(input).toHaveValue('');
  expect(screen.getByLabelText('订阅名称')).toHaveValue('');
  expect(screen.getByLabelText('自定义 User-Agent')).toHaveValue('');
});
function open(call: jest.Mock) {
  global.fetch = call;
  render(<TVBoxPanel refresh={jest.fn()} />);
  expect(screen.queryByText('预览订阅')).toBeNull();
  fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
    target: { value: url },
  });
  fireEvent.click(screen.getByText('添加订阅'));
}
it('adds the first usable repository once and skips cycles and unavailable rows', async () => {
  const child = 'https://feed.example/child';
  const call = jest
    .fn()
    .mockResolvedValueOnce(ok({ rows: [], folders: [{ url }, { url: child }] }))
    .mockResolvedValueOnce(
      ok({
        version: 'v',
        folders: [],
        rows: [
          { key: 'a' },
          { key: 'b', kind: 'live' },
          { key: 'c', reason: '不可用' },
        ],
      })
    )
    .mockResolvedValueOnce(ok({}));
  open(call);
  await screen.findByText(/已添加 2 个片源，另有 1 个未导入/);
  expect(call).toHaveBeenCalledTimes(3);
  expect(JSON.parse(call.mock.calls[2][1].body)).toEqual({
    action: 'import',
    url: child,
    keys: ['a', 'b'],
    pins: {},
    auto: true,
    version: 'v',
  });
  expect(screen.queryByRole('checkbox')).toBeNull();
});
it('asks for trust only once and invalidates approval on address change', async () => {
  const jar = 'https://cdn.example/plugin';
  const sha256 = 'a'.repeat(64);
  const response = ok({
    version: 'v',
    folders: [],
    rows: [{ key: 'p', phone: { jar, ext: '' } }],
    inspections: { [jar]: { sha256, suggestedHosts: ['a.example'] } },
  });
  const call = jest
    .fn()
    .mockResolvedValueOnce(response)
    .mockResolvedValueOnce(response)
    .mockResolvedValueOnce(ok({}));
  open(call);
  await screen.findByText('信任并添加');
  expect(call).toHaveBeenCalledTimes(1);
  fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
    target: { value: url + '2' },
  });
  fireEvent.click(screen.getByText('添加订阅'));
  fireEvent.click(await screen.findByText('信任并添加'));
  await screen.findByText('已添加 1 个片源');
  expect(JSON.parse(call.mock.calls[2][1].body)).toMatchObject({
    url: url + '2',
    action: 'import',
    keys: ['p'],
    pins: { [jar]: { sha256, hosts: ['a.example'] } },
  });
});
it('defers temporary failures to the phone only after consent and excludes invalid files', async () => {
  const jar = 'https://cdn.example/plugin';
  const bad = jar + '-bad';
  const call = jest
    .fn()
    .mockResolvedValueOnce(
      ok({
        version: 'v',
        folders: [],
        rows: [
          { key: 'phone', phone: { jar, ext: 'https://cdn.example/list' } },
          { key: 'broken', phone: { jar: bad, ext: '' } },
        ],
        inspections: {
          [jar]: { error: '超时', retryOnDevice: true },
          [bad]: { error: '格式错误' },
        },
      })
    )
    .mockResolvedValueOnce(ok({}));
  open(call);
  await screen.findByText(/部分插件将由手机/);
  expect(call).toHaveBeenCalledTimes(1);
  fireEvent.click(screen.getByText('信任并添加'));
  await screen.findByText(/已添加 1 个片源/);
  expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
    keys: ['phone'],
    pins: { [jar]: { devicePin: true, sha256: '', hosts: ['cdn.example'] } },
  });
});
it('repairs an existing feed without replacing approvals or adding excluded regular sources', async () => {
  const jar = 'https://cdn.example/shared.jar';
  global.fetch = jest.fn().mockResolvedValueOnce(
    ok({
      rows: [
        { key: 'saved', phone: { jar, ext: 'https://other.example/data' } },
        { key: 'missed', phone: { jar, ext: '' } },
        { key: 'excluded' },
      ],
      inspections: { [jar]: { error: '超时', retryOnDevice: true } },
      version: 'v',
      folders: [],
    })
  );
  const plan = await prepareSubscription(
    url,
    [{ url, keys: ['saved'], auto: false, checked: '' }],
    new AbortController().signal
  );
  expect(plan).toMatchObject({
    keys: ['missed'],
    auto: false,
    pins: { [jar]: { devicePin: true, hosts: [] } },
  });
});
it('does not import a feed with no usable sources', async () => {
  const call = jest.fn().mockResolvedValueOnce(ok({ rows: [], folders: [] }));
  open(call);
  expect(await screen.findByRole('alert')).toHaveTextContent(
    '没有找到可用片源'
  );
  expect(call).toHaveBeenCalledTimes(1);
});

it('requires confirmation for verified Guard entries, including a Guard-only feed', async () => {
  const jar = 'https://cdn.example/plugin.jar';
  const guarded = {
    key: 'blocked',
    kind: 'jar',
    phone: { jar, ext: '', spider: 'ExampleGuard' },
  };
  const regular = {
    key: 'portable',
    kind: 'jar',
    phone: { jar, ext: '', spider: 'Example' },
  };
  const preview = {
    version: 'v',
    folders: [],
    inspections: { [jar]: { sha256: 'd'.repeat(64), nativeGuard: true } },
  };
  const call = jest
    .fn()
    .mockResolvedValueOnce(
      ok({ ...preview, rows: [guarded, regular, { key: 'cms' }] })
    )
    .mockResolvedValueOnce(ok({ ...preview, rows: [guarded] }))
    .mockResolvedValueOnce(ok({}));
  global.fetch = call;
  const signal = new AbortController().signal;
  expect(await prepareSubscription(url, [], signal)).toMatchObject({
    keys: ['blocked', 'portable', 'cms'],
    skipped: 0,
    guardCount: 1,
  });
  open(call);
  await screen.findByText(/包含 1 个 Guard 入口/);
  expect(call).toHaveBeenCalledTimes(2);
  fireEvent.click(screen.getByText('信任并添加'));
  await screen.findByText(/已添加 1 个片源/);
  const payload = JSON.parse(call.mock.calls[2][1].body);
  expect(payload).toMatchObject({
    keys: ['blocked'],
    pins: { [jar]: { sha256: 'd'.repeat(64) } },
  });
  expect(payload).not.toHaveProperty('guardCount');
});
