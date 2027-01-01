import { ReactNode, useState } from 'react';

import type { AdminConfig } from '@/lib/admin.types';
import { phoneApi } from '@/lib/tvbox';

import DongpianSource from './DongpianSource';
import TVBoxPanel from './TVBoxPanel';

export function sourceSection(key: string) {
  return ['videoSource', 'liveSource', 'sourceScriptLab', 'webLive'].includes(
    key
  )
    ? 'tvbox'
    : key;
}

type Source = {
  key: string;
  name: string;
  disabled?: boolean;
  type: '点播' | '直播' | '手机插件';
};

type Props = {
  config: AdminConfig;
  owner: boolean;
  keys: Set<string>;
  refresh: () => Promise<void>;
  video: ReactNode;
  live: ReactNode;
};
const control =
  'min-w-0 rounded-lg border border-white/15 bg-zinc-900 px-3 py-2 text-sm text-zinc-100';
const pageSize = 30;

export default function TVBoxManager({
  config,
  owner,
  keys: subscribed,
  refresh,
  video,
  live,
}: Props) {
  const [query, setQuery] = useState('');
  const [type, setType] = useState('全部');
  const [limit, setLimit] = useState(pageSize);
  const [advanced, setAdvanced] = useState('');
  const [busy, setBusy] = useState(false);
  const [importing, setImporting] = useState(false);
  const [error, setError] = useState('');
  const rows: Source[] = [
    ...(config.SourceConfig || []).map<Source>(
      ({ key, name, disabled, api }) => ({
        key,
        name,
        disabled,
        type: api === phoneApi + key ? '手机插件' : '点播',
      })
    ),
    ...(config.LiveConfig || []).map<Source>(({ key, name, disabled }) => ({
      key,
      name,
      disabled,
      type: '直播',
    })),
  ];
  const selected = rows.filter((row) => subscribed.has(row.key));
  const legacy = rows.filter((row) => !subscribed.has(row.key));
  const active = selected.filter((row) => !row.disabled);
  const keyword = query.trim().toLowerCase();
  const filtered = selected.filter(
    (row) =>
      (type === '全部' || type === row.type) &&
      (row.name + ' ' + row.key).toLowerCase().includes(keyword)
  );

  async function save(route: string, body: Record<string, unknown>) {
    if (busy || importing) return;
    setBusy(true);
    setError('');
    try {
      const response = await fetch('/api/admin/' + route, {
        method: 'POST',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(body),
      });
      if (!response.ok)
        throw new Error((await response.json()).error || '保存失败');
      await refresh();
    } catch (e) {
      setError(e instanceof Error ? e.message : '保存失败，请重试');
    } finally {
      setBusy(false);
    }
  }

  return (
    <div className='space-y-5'>
      {owner ? (
        <fieldset disabled={busy} className='min-w-0'>
          <TVBoxPanel
            hasLegacy={legacy.length > 0}
            subs={config.TVBoxSubscriptions}
            refresh={refresh}
            onBusy={setImporting}
          />
          <DongpianSource />
        </fieldset>
      ) : (
        <p className='text-sm text-zinc-400'>
          仅站长可添加和管理 TVBox 订阅。你可以管理已导入的片源。
        </p>
      )}
      <fieldset
        disabled={busy || importing}
        className='min-w-0 space-y-4 text-sm'
      >
        {(selected.length > 0 || !owner) && (
          <>
            {error && (
              <p role='alert' className='text-red-400'>
                {error}
              </p>
            )}
            <div className='flex flex-wrap items-center gap-2'>
              <h3 className='mr-auto font-semibold text-white'>
                片源列表{' '}
                <span className='ml-1 text-xs font-normal text-zinc-400'>
                  已启用 {active.length} / {selected.length}
                </span>
              </h3>
              <select
                aria-label='筛选片源'
                className={control}
                value={type}
                onChange={(e) => {
                  setType(e.target.value);
                  setLimit(pageSize);
                }}
              >
                {['全部', '点播', '手机插件', '直播'].map((t) => (
                  <option key={t}>{t}</option>
                ))}
              </select>
              <input
                type='search'
                className={control + ' w-full sm:w-52'}
                placeholder='搜索片源名称或标识'
                aria-label='搜索片源'
                value={query}
                onChange={(e) => {
                  setQuery(e.target.value);
                  setLimit(pageSize);
                }}
              />
            </div>
            <ul className='divide-y divide-white/10 rounded-xl border border-white/10 px-4'>
              {!filtered.length && (
                <li className='py-6 text-center text-zinc-400'>
                  {rows.length ? '没有匹配的片源' : '暂无片源'}
                </li>
              )}
              {filtered.slice(0, limit).map((row) => {
                const action = row.disabled ? '启用' : '停用';
                return (
                  <li
                    key={row.type + row.key}
                    className='flex items-center gap-3 py-3'
                  >
                    <div className='min-w-0 flex-1'>
                      <p className='break-all font-medium text-zinc-100'>
                        {row.name}
                      </p>
                      <p className='mt-1 text-xs text-zinc-400'>
                        TVBox · {row.type}
                        {row.type !== '直播' &&
                          config.SpecialSourceApis?.includes(row.key) &&
                          ' · 特殊源'}
                        {' · '}
                        {row.disabled ? '已停用' : '已启用'}
                      </p>
                    </div>
                    <button
                      type='button'
                      className={control + ' shrink-0 hover:border-red-400'}
                      aria-label={action + ' ' + row.name}
                      onClick={() =>
                        void save(row.type === '直播' ? 'live' : 'source', {
                          key: row.key,
                          action: row.disabled ? 'enable' : 'disable',
                        })
                      }
                    >
                      {action}
                    </button>
                  </li>
                );
              })}
            </ul>
            {filtered.length > limit && (
              <button
                type='button'
                className={control + ' w-full'}
                onClick={() => setLimit((n) => n + pageSize)}
              >
                显示更多片源
              </button>
            )}
          </>
        )}
        <details className='rounded-xl border border-white/10 p-4'>
          <summary className='cursor-pointer font-medium text-zinc-300'>
            高级设置
          </summary>
          <div className='my-4 flex flex-wrap gap-2'>
            {['点播设置', '直播设置'].map((label) => (
              <button
                key={label}
                type='button'
                aria-pressed={advanced === label}
                onClick={() => setAdvanced(label)}
                className={
                  control +
                  ' aria-pressed:border-red-400 aria-pressed:text-red-400'
                }
              >
                {label}
              </button>
            ))}
          </div>
          {advanced === '点播设置' && video}
          {advanced === '直播设置' && live}
        </details>
      </fieldset>
    </div>
  );
}
