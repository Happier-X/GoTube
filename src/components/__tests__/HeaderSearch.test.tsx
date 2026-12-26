import { act, fireEvent, render, screen } from '@testing-library/react';

import HeaderSearch from '../HeaderSearch';

const mockPush = jest.fn();
jest.mock('next/navigation', () => ({ useRouter: () => ({ push: mockPush }) }));
jest.mock('@/lib/db.client', () => ({
  getSearchHistory: async () => ['上次搜索'],
  addSearchHistory: async () => undefined,
}));
jest.mock('@/lib/douban.client', () => ({
  getDoubanCategories: async () => ({ list: [{ title: '今日热门' }] }),
}));

const originalFetch = global.fetch;
afterEach(() => {
  global.fetch = originalFetch;
  jest.clearAllMocks();
});

test('快捷键打开，展示历史和热门，Esc 恢复当前搜索词', async () => {
  render(<HeaderSearch currentQuery='原词' />);
  fireEvent.keyDown(document, { key: 'k', ctrlKey: true });
  const input = screen.getByRole('combobox');
  expect(document.activeElement).toBe(input);
  fireEvent.click(screen.getByLabelText('清空搜索'));
  await screen.findByText('今日热门');
  expect(screen.getByText('上次搜索')).toBeTruthy();
  fireEvent.keyDown(input, { key: 'Escape' });
  expect(screen.queryByRole('listbox')).toBeNull();
  expect((input as HTMLInputElement).value).toBe('原词');
});

test('旧请求晚返回时保留新结果，键盘选中后跳转详情', async () => {
  let finish: (value: unknown) => void = () => undefined;
  global.fetch = jest
    .fn()
    .mockImplementationOnce(
      () =>
        new Promise((resolve) => {
          finish = resolve;
        })
    )
    .mockResolvedValueOnce({
      ok: true,
      json: async () => ({ data: [{ title: '新片', id: '123' }] }),
    });
  render(<HeaderSearch currentQuery='' />);
  fireEvent.keyDown(document, { key: '/' });
  const input = screen.getByRole('combobox');
  fireEvent.change(input, { target: { value: '旧' } });
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 250));
  });
  fireEvent.change(input, { target: { value: '新' } });
  await screen.findByText('新片');
  await act(async () => {
    finish({
      ok: true,
      json: async () => ({ data: [{ title: '旧片', id: '456' }] }),
    });
  });
  expect(screen.queryByText('旧片')).toBeNull();
  screen.getByRole('option').scrollIntoView = jest.fn();
  fireEvent.keyDown(input, { key: 'ArrowDown' });
  fireEvent.submit(screen.getByRole('search'));
  expect(mockPush).toHaveBeenCalledWith(
    expect.stringContaining('/detail?douban_id=123')
  );
});
