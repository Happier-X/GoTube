import { fireEvent, render, screen, waitFor } from '@testing-library/react';

import AdminPage from '../page';

jest.mock('@/components/PageLayout', () => ({
  __esModule: true,
  default: ({ children }: { children: React.ReactNode }) => children,
}));
jest.mock('@/components/DataMigration', () => () => null);

const originalFetch = global.fetch;
const originalScroll = HTMLElement.prototype.scrollTo;

beforeEach(() => {
  HTMLElement.prototype.scrollTo = jest.fn();
  localStorage.setItem('admin_active_section', 'videoSource');
});

afterEach(() => {
  global.fetch = originalFetch;
  HTMLElement.prototype.scrollTo = originalScroll;
  localStorage.removeItem('admin_active_section');
  window.history.replaceState(null, '', '/');
});

function openAdmin(role: 'admin' | 'owner', path = '/admin') {
  window.history.replaceState(null, '', path);
  global.fetch = jest.fn().mockResolvedValue({
    ok: true,
    json: async () => ({ Role: role, Config: { SourceConfig: [] } }),
  });
  render(<AdminPage />);
}

it.each(['videoSource', 'liveSource', 'sourceScriptLab', 'webLive'])(
  'opens the single TVBox manager from %s',
  async (old) => {
    localStorage.setItem('admin_active_section', old);
    openAdmin('owner');
    expect(await screen.findByLabelText('TVBox 订阅地址')).toBeVisible();
    const picker = screen.getByLabelText('选择设置项');
    expect(picker).toHaveValue('tvbox');
    expect(
      screen.queryByRole('option', { name: /^(视频源|电视直播|视频源脚本)$/ })
    ).toBeNull();
    expect(screen.queryByRole('button', { name: '恢复兼容模式' })).toBeNull();
    fireEvent.change(picker, { target: { value: 'dataMigration' } });
    fireEvent.click(screen.getByRole('button', { name: 'TVBox 片源' }));
    expect(window.location.search).toBe('?section=tvbox');
    fireEvent.change(picker, { target: { value: 'dataMigration' } });
    expect(window.location.search).toBe('');
  }
);

it('takes the owner directly to the subscription form', async () => {
  localStorage.removeItem('admin_active_section');
  openAdmin('owner', '/admin?section=tvbox');
  expect(await screen.findByLabelText('TVBox 订阅地址')).toBeVisible();
  expect(screen.getByRole('button', { name: '添加订阅' })).toBeEnabled();
});

it('shows admins the unified list without subscription controls', async () => {
  openAdmin('admin', '/admin?section=liveSource');
  expect(await screen.findByText(/仅站长可添加和管理/)).toBeVisible();
  expect(screen.queryByLabelText('TVBox 订阅地址')).toBeNull();
  expect(
    screen.queryByRole('button', { name: '仅使用 TVBox 订阅源' })
  ).toBeNull();
});

it('filters and toggles live sources and never allows old sources to be enabled', async () => {
  const cfg = {
    SourceConfig: [{ key: 'old', name: '旧电影', api: 'https://example.org' }],
    LiveConfig: [{ key: 'live', name: '广播电视', disabled: false }],
    TVBoxSubscriptions: [
      {
        url: 'https://example.org/tv',
        keys: ['live'],
        checked: '2026-01-01',
        auto: false,
      },
    ],
    TVBoxOnly: false,
  };
  const fetchMock = jest.fn(async (path: string, init?: RequestInit) => {
    if (init?.body) {
      const body = JSON.parse(String(init.body));
      if (path === '/api/admin/live')
        cfg.LiveConfig[0].disabled = body.action === 'disable';
    }
    return {
      ok: true,
      json: async () => ({ Role: 'owner', Config: { ...cfg } }),
    };
  });
  global.fetch = fetchMock as unknown as typeof fetch;
  render(<AdminPage />);
  const search = await screen.findByLabelText('搜索片源');
  fireEvent.change(search, { target: { value: '广播' } });
  expect(screen.queryByText('旧电影')).toBeNull();
  fireEvent.click(screen.getByRole('button', { name: '停用 广播电视' }));
  const enable = await screen.findByRole('button', { name: '启用 广播电视' });
  await waitFor(() => expect(enable).toBeEnabled());
  fireEvent.click(enable);
  await screen.findByRole('button', { name: '停用 广播电视' });
  fireEvent.change(search, { target: { value: '' } });
  expect(screen.queryByRole('option', { name: '旧源' })).toBeNull();
  expect(screen.queryByText('旧电影')).toBeNull();
  expect(screen.queryByRole('button', { name: '停用 旧电影' })).toBeNull();
  expect(
    fetchMock.mock.calls.filter(([url]) => url === '/api/admin/tvbox')
  ).toHaveLength(0);
});
