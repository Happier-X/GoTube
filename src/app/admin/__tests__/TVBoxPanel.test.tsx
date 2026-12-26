import { fireEvent, render, screen, waitFor } from '@testing-library/react';

import TVBoxPanel from '../TVBoxPanel';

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
    expect(screen.getByLabelText('TVBox 订阅地址')).toBeVisible();
    fireEvent.change(screen.getByLabelText('TVBox 订阅地址'), {
      target: { value: 'https://site.example/list' },
    });
    fireEvent.click(screen.getByText('预览订阅'));
    fireEvent.click(await screen.findByText('第一仓 ›'));
    expect(await screen.findByLabelText(/未绑定/)).toBeDisabled();
    fireEvent.click(screen.getByText('全选可导入项'));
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
