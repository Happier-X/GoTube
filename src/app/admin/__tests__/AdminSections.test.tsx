import { fireEvent, render, screen } from '@testing-library/react';

import { AdminItem, AdminSections, availableSections } from '../AdminSections';

const base = { icon: null, render: () => null };
const items: AdminItem[] = [
  {
    ...base,
    group: '系统维护',
    key: 'configFile',
    title: '配置文件',
    ownerOnly: true,
  },
  { ...base, group: '常用', key: 'siteConfig', title: '站点配置' },
  { ...base, group: '外部服务', key: 'emailConfig', title: '邮件服务' },
];

it('ignores stale and owner-only selections for admins', () => {
  for (const key of ['configFile', 'missing']) {
    const result = availableSections(items, false, key);
    expect(result.active.key).toBe('siteConfig');
    expect(result.groups.map((g) => g.name)).toEqual(['常用', '外部服务']);
  }
});

it('shows common settings and lets the user expand one group at a time', () => {
  const select = jest.fn();
  render(
    <AdminSections
      {...availableSections(items, true, 'siteConfig')}
      onSelect={select}
    />
  );
  const button = (name: string) => screen.getByRole('button', { name });
  expect(button('站点配置')).toHaveAttribute('aria-current', 'page');
  expect(button('外部服务')).toHaveAttribute('aria-expanded', 'false');
  fireEvent.click(button('外部服务'));
  expect(select).not.toHaveBeenCalled();
  fireEvent.click(button('邮件服务'));
  expect(select).toHaveBeenCalledWith('emailConfig');
  fireEvent.click(button('系统维护'));
  expect(button('外部服务')).toHaveAttribute('aria-expanded', 'false');
  expect(button('配置文件')).toBeInTheDocument();
});

it('restores a permitted group and supports the mobile selector', () => {
  const select = jest.fn();
  render(
    <AdminSections
      {...availableSections(items, true, 'configFile')}
      onSelect={select}
    />
  );
  expect(screen.getByRole('button', { name: '系统维护' })).toHaveAttribute(
    'aria-expanded',
    'true'
  );
  const picker = screen.getByRole('combobox');
  expect(picker).toHaveValue('configFile');
  fireEvent.change(picker, { target: { value: 'siteConfig' } });
  expect(select).toHaveBeenCalledWith('siteConfig');
});
