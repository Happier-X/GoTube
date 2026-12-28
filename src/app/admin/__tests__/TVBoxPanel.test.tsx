import { fireEvent, render, screen, waitFor } from '@testing-library/react';

import { localBox } from '@/lib/tvbox';

import TVBoxPanel from '../TVBoxPanel';

it('stops detection between batches without losing finished checks or selections', async () => {
  const original = global.fetch;
  const rows = Array.from({ length: 14 }, (_, i) => ({
    key: 'test' + i,
    kind: 'cms',
    name: '片库' + i,
    url: 'https://example.org/' + i,
  }));
  const call = jest
    .fn()
    .mockResolvedValueOnce({
      ok: true,
      json: async () => ({ version: 'v', folders: [], rows }),
    })
    .mockResolvedValueOnce({
      ok: true,
      json: async () => ({ checks: { test0: '响应 32 ms' } }),
    })
    .mockImplementationOnce(
      (_url, { signal }) =>
        new Promise((_, reject) => {
          signal.addEventListener('abort', () => reject(new Error('stopped')), {
            once: true,
          });
        })
    );
  global.fetch = call;
  try {
    render(<TVBoxPanel refresh={jest.fn()} />);
    fireEvent.click(screen.getByText('手动设置'));
    fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
      target: { value: 'https://site.example/sub' },
    });
    fireEvent.click(screen.getByText('预览订阅'));
    fireEvent.click(await screen.findByText('检测所选'));
    await screen.findByText('检测中 6 / 14');
    fireEvent.click(screen.getByRole('button', { name: '停止检测' }));
    await screen.findByText('已停止检测，完成 6 / 14');
    expect(call).toHaveBeenCalledTimes(3);
    expect(screen.getByText('响应 32 ms')).toBeVisible();
    expect(screen.getByText('导入所选 (14)')).toBeEnabled();
  } finally {
    global.fetch = original;
  }
});

it('previews local sources without auto-selecting anything or leaking their addresses', async () => {
  const original = global.fetch;
  const refresh = jest.fn().mockResolvedValue(undefined);
  const eligible = {
    name: '原片库',
    key: 'tb_cms_test',
    kind: 'cms',
    url: 'https://example.org/vod?token=hidden',
    reuse: { key: 'old', name: '原片库', disabled: true },
  };
  const fetchMock = jest
    .fn()
    .mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        version: 'snapshot',
        folders: [],
        rows: [
          eligible,
          { key: 'conflict', kind: 'live', name: '冲突源', reason: '地址冲突' },
        ],
      }),
    })
    .mockResolvedValueOnce({ ok: true, json: async () => ({ success: true }) });
  global.fetch = fetchMock;
  try {
    render(<TVBoxPanel hasLegacy refresh={refresh} />);
    fireEvent.click(screen.getByText('手动设置'));
    fireEvent.click(screen.getByRole('button', { name: '迁移旧源' }));
    const box = await screen.findByLabelText(/原片库/);
    expect(box).not.toBeChecked();
    expect(screen.getByLabelText(/冲突源/)).toBeDisabled();
    expect(screen.getByText(/保持停用/)).toBeVisible();
    expect(screen.queryByText('定时更新')).toBeNull();
    expect(screen.queryByText(/token=hidden/)).toBeNull();
    fireEvent.click(box);
    fireEvent.click(screen.getByRole('button', { name: '迁移所选 (1)' }));
    await waitFor(() => expect(refresh).toHaveBeenCalled());
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toMatchObject({
      action: 'import',
      keys: [eligible.key],
      url: localBox,
      auto: false,
      version: 'snapshot',
    });
  } finally {
    global.fetch = original;
  }
});

it('requires a reviewed plugin pin before a phone-only source can be imported', async () => {
  const original = global.fetch;
  const jar = 'https://plugins.example/test.jar';
  const fetchMock = jest
    .fn()
    .mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        version: 'v',
        folders: [],
        rows: [
          {
            key: 'spider',
            name: '本地视频',
            kind: 'jar',
            reason: '需绑定独立运行服务',
            phone: { jar, spider: 'Example', siteKey: 'Example', ext: '' },
          },
        ],
      }),
    })
    .mockResolvedValueOnce({ ok: true, json: async () => ({ success: true }) });
  global.fetch = fetchMock;
  try {
    const refresh = jest.fn();
    render(<TVBoxPanel refresh={refresh} />);
    fireEvent.click(screen.getByText('手动设置'));
    fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
      target: { value: 'https://site.example/sub' },
    });
    fireEvent.click(screen.getByText('预览订阅'));
    const box = await screen.findByLabelText(/本地视频/);
    expect(box).toBeDisabled();
    fireEvent.click(screen.getByText('高级设置与插件详情'));
    fireEvent.change(screen.getByLabelText('插件 SHA-256 ' + jar), {
      target: { value: 'b'.repeat(64) },
    });
    expect(box).toBeDisabled();
    fireEvent.click(screen.getByLabelText('选中此版本及关联片源'));
    expect(box).toBeChecked();
    expect(screen.getByText('检测所选')).toBeDisabled();
    fireEvent.click(screen.getByText('信任插件并导入 (1)'));
    await waitFor(() => expect(refresh).toHaveBeenCalled());
    expect(JSON.parse(fetchMock.mock.calls[1][1].body)).toMatchObject({
      keys: ['spider'],
      pins: { [jar]: { sha256: 'b'.repeat(64), hosts: [] } },
    });
  } finally {
    global.fetch = original;
  }
});

it('previews, checks and imports only selected sources', async () => {
  const original = global.fetch;
  const refresh = jest.fn().mockResolvedValue(undefined);
  const call = jest.fn();
  global.fetch = call;
  try {
    for (const result of [
      {
        version: '1',
        folders: [{ name: '第一仓', url: 'https://site.example/sub' }],
        rows: [],
      },
      {
        version: '2',
        folders: [],
        rows: [
          {
            name: '电影源',
            kind: 'cms',
            key: 'a',
            url: 'https://site.example/api',
          },
          {
            name: '未绑定',
            kind: 'jar',
            key: 'b',
            reason: '需绑定独立运行服务',
          },
        ],
      },
      { checks: { a: '响应 30 ms' } },
      { success: true },
    ])
      call.mockResolvedValueOnce({ ok: true, json: async () => result });
    render(<TVBoxPanel refresh={refresh} />);
    fireEvent.click(screen.getByText('手动设置'));
    expect(screen.getByLabelText('TVBox 订阅地址')).toBeVisible();
    fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
      target: { value: 'https://site.example/list' },
    });
    fireEvent.click(screen.getByText('预览订阅'));
    fireEvent.click(await screen.findByText('第一仓 ›'));
    expect(await screen.findByLabelText(/未绑定/)).toBeDisabled();
    expect(screen.getByLabelText(/电影源/)).toBeChecked();
    expect(screen.getByText('取消全选')).toBeEnabled();
    fireEvent.click(screen.getByText('检测所选'));
    await screen.findByText('响应 30 ms');
    fireEvent.click(screen.getByText('导入所选 (1)'));
    await waitFor(() => expect(refresh).toHaveBeenCalledTimes(1));
    expect(JSON.parse(call.mock.calls[3][1].body)).toMatchObject({
      action: 'import',
      url: 'https://site.example/sub',
      version: '2',
      keys: ['a'],
    });
  } finally {
    global.fetch = original;
  }
});

it('previews a pasted URL once and defaults to all usable VOD and live sources', async () => {
  const original = global.fetch;
  const url = 'https://feed.example/box';
  const call = jest
    .fn()
    .mockResolvedValueOnce({
      ok: true,
      json: async () => ({
        version: 'v',
        folders: [],
        rows: [
          { key: 'a', kind: 'cms', name: '影片' },
          { key: 'b', kind: 'live', name: '频道' },
          { key: 'c', kind: 'live', name: '冲突', reason: '冲突' },
        ],
      }),
    })
    .mockResolvedValueOnce({ ok: true, json: async () => ({ success: true }) });
  global.fetch = call;
  try {
    render(<TVBoxPanel refresh={jest.fn()} />);
    fireEvent.click(screen.getByText('手动设置'));
    fireEvent.paste(screen.getByLabelText('TVBox 订阅地址'), {
      clipboardData: { getData: () => url },
    });
    expect(await screen.findByLabelText(/影片/)).toBeChecked();
    expect(screen.getByLabelText(/频道/)).toBeChecked();
    expect(screen.getByLabelText(/冲突/)).not.toBeChecked();
    expect(screen.getByLabelText('定时更新')).toBeChecked();
    expect(call).toHaveBeenCalledTimes(1);
    fireEvent.click(screen.getByText('导入所选 (2)'));
    await screen.findByText('已同步 2 个源');
    expect(JSON.parse(call.mock.calls[1][1].body)).toMatchObject({
      action: 'import',
      url,
      keys: ['a', 'b'],
      auto: true,
    });
  } finally {
    global.fetch = original;
  }
});
