import { fireEvent, render, screen } from '@testing-library/react';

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

it('opens TVBox from video sources and updates the mobile selector', async () => {
  openAdmin('owner');
  fireEvent.click(await screen.findByRole('button', { name: '添加 TVBox 源' }));
  expect(screen.getByLabelText('TVBox 订阅地址')).toBeVisible();
  expect(screen.getByLabelText('选择设置项')).toHaveValue('tvbox');
  expect(window.location.search).toBe('?section=tvbox');
  fireEvent.change(screen.getByLabelText('选择设置项'), {
    target: { value: 'videoSource' },
  });
  expect(window.location.search).toBe('');
  fireEvent.click(screen.getByRole('button', { name: 'TVBox 订阅' }));
  expect(screen.getByLabelText('TVBox 订阅地址')).toBeVisible();
});

it('takes the owner directly to the subscription form', async () => {
  openAdmin('owner', '/admin?section=tvbox');
  expect(await screen.findByLabelText('TVBox 订阅地址')).toBeVisible();
  expect(screen.getByRole('button', { name: '预览订阅' })).toBeEnabled();
});

it('explains the owner restriction and hides the import controls for admins', async () => {
  openAdmin('admin');
  expect(await screen.findByText('仅站长可添加和管理 TVBox 订阅。')).toBeVisible();
  expect(screen.queryByRole('button', { name: 'TVBox 订阅' })).toBeNull();
  expect(screen.queryByRole('option', { name: 'TVBox 订阅' })).toBeNull();
  expect(screen.queryByLabelText('TVBox 订阅地址')).toBeNull();
});
