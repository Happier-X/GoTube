import { ChevronDown } from 'lucide-react';
import { ReactNode, useState } from 'react';

const sections = [
  '常用',
  '账号与外观',
  '内容与播放',
  '外部服务',
  '系统维护',
] as const;
type Section = (typeof sections)[number];

export type AdminItem = {
  key: string;
  title: string;
  group: Section;
  icon: ReactNode;
  ownerOnly?: boolean;
  render: () => ReactNode;
};

export function availableSections(
  items: AdminItem[],
  owner: boolean,
  key: string
) {
  const visible = items.filter((item) => owner || !item.ownerOnly);
  const groups = sections
    .map((name) => ({
      name,
      items: visible.filter((item) => item.group === name),
    }))
    .filter((group) => group.items.length > 0);
  const active =
    visible.find((item) => item.key === key) ??
    visible.find((item) => item.key === 'siteConfig') ??
    visible[0];
  return { groups, active };
}

export function AdminSections({
  groups,
  active,
  onSelect,
}: ReturnType<typeof availableSections> & { onSelect: (key: string) => void }) {
  const [expanded, setExpanded] = useState<Section | null>(active.group);
  const select = (key: string) => {
    const group = groups.find((g) => g.items.some((item) => item.key === key));
    if (group) setExpanded(group.name);
    onSelect(key);
  };
  return (
    <nav
      aria-label='管理员设置分区'
      className='lg:w-52 lg:shrink-0 lg:overflow-y-auto'
    >
      <select
        aria-label='选择设置项'
        value={active.key}
        onChange={(e) => select(e.target.value)}
        className='w-full rounded-xl border border-white/10 bg-zinc-900 px-3 py-3 text-sm text-white lg:hidden'
      >
        {groups.map((group) => (
          <optgroup key={group.name} label={group.name}>
            {group.items.map((item) => (
              <option key={item.key} value={item.key}>
                {item.title}
              </option>
            ))}
          </optgroup>
        ))}
      </select>
      <div className='hidden lg:block'>
        {groups.map(({ name, items }) => {
          const open = name === '常用' || expanded === name;
          return (
            <div
              key={name}
              className='border-b border-white/10 py-1 first:pt-0 last:border-0'
            >
              {name !== '常用' && (
                <button
                  type='button'
                  aria-expanded={open}
                  onClick={() => setExpanded(open ? null : name)}
                  className='flex w-full items-center justify-between px-3 py-3 text-sm font-medium text-zinc-300 hover:text-white'
                >
                  {name}
                  <ChevronDown size={16} className={open ? 'rotate-180' : ''} />
                </button>
              )}
              {open &&
                items.map((item) => (
                  <button
                    key={item.key}
                    type='button'
                    aria-current={item.key === active.key ? 'page' : undefined}
                    onClick={() => select(item.key)}
                    className='flex w-full items-center gap-3 rounded-lg px-3 py-3 text-sm text-zinc-300 hover:bg-white/5 aria-[current=page]:bg-red-500/10 aria-[current=page]:font-semibold aria-[current=page]:text-red-400'
                  >
                    {item.icon}
                    {item.title}
                  </button>
                ))}
            </div>
          );
        })}
      </div>
    </nav>
  );
}
