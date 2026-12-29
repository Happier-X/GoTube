import { useState } from 'react';
import {
  needsNativeLoader,
  PluginSelection,
  suggestedHosts,
} from './tvbox-preview';

import type { BoxRow, PhoneApproval, PhoneInspection } from '@/lib/tvbox';
import {
  checkPhoneJar,
  checkPhoneScript,
  MAX_PHONE_JAR_BYTES,
  MAX_PHONE_SCRIPT_BYTES,
} from '@/lib/tvbox-jar';

const field = 'w-full rounded-lg border border-white/10 bg-black/20 px-3 py-2';

export default function TVBoxPluginApproval({
  jar,
  rows,
  inspection,
  pending,
  approved,
  previous,
  onTrust,
  onHosts,
  onInspect,
  setBusy,
}: {
  jar: string;
  rows: BoxRow[];
  inspection?: PhoneInspection;
  pending: boolean;
  approved?: PluginSelection;
  previous?: PhoneApproval;
  onTrust: (pin?: PhoneApproval) => void;
  onHosts: (pin: PluginSelection) => void;
  onInspect: () => void;
  setBusy: (value: boolean) => void;
}) {
  const detected =
    inspection && 'sha256' in inspection ? inspection.sha256 : '';
  const [manual, setManual] = useState<string>();
  const [manualNative, setManualNative] = useState(false);
  const [hostText, setHostText] = useState(approved?.hosts.join(',') || '');
  const [error, setError] = useState('');
  const sha256 = manual ?? detected;
  const valid = /^[a-f0-9]{64}$/.test(sha256);
  const changed = previous && valid && previous.sha256 !== sha256;
  const hosts = Array.from(new Set(hostText.split(/[,，\s]+/).filter(Boolean)));
  const engine = rows[0]?.phone?.engine;
  const scripts = !!engine;
  const suggestions = suggestedHosts(rows, inspection);
  const invalidDomain = (host: string) =>
    !/^[a-z0-9.-]{1,245}\.[a-z]{2,}$/.test(host) ||
    host.includes('..') ||
    /\.(local|localhost|internal)$/.test(host);
  const invalidHost = hosts.some(invalidDomain);
  function updateHosts(value: string) {
    const next = Array.from(
      new Set(
        value
          .toLowerCase()
          .split(/[,，\s]+/)
          .filter(Boolean)
      )
    );
    if (approved) {
      if (next.length > 12 || next.some(invalidDomain)) onTrust();
      else onHosts({ ...approved, hosts: next });
    }
    setHostText(value.toLowerCase());
  }
  function updateManual(value?: string) {
    if (approved) onTrust();
    setManualNative(false);
    setManual(value);
    setError('');
  }
  async function chooseFile(file: File) {
    updateManual('');
    setBusy(true);
    try {
      if (file.size > (scripts ? MAX_PHONE_SCRIPT_BYTES : MAX_PHONE_JAR_BYTES))
        throw new Error(scripts ? '脚本超过 1 MiB' : '插件超过 8 MiB');
      const bytes = await file.arrayBuffer();
      if (scripts) checkPhoneScript(bytes);
      else setManualNative(checkPhoneJar(bytes).nativeGuard);
      const digest = await crypto.subtle.digest('SHA-256', bytes);
      setManual(
        Array.from(new Uint8Array(digest), (x) =>
          x.toString(16).padStart(2, '0')
        ).join('')
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : '指纹计算失败');
    } finally {
      setBusy(false);
    }
  }
  const names =
    rows
      .slice(0, 3)
      .map((row) => row.name)
      .join('、') + (rows.length > 3 ? ' 等' : '');
  if (pending)
    return (
      <div
        role='status'
        className='space-y-1 rounded-lg border border-white/10 p-3 text-xs text-zinc-400'
      >
        <p className='break-all'>{new URL(jar).hostname} · 正在识别插件…</p>
        <p className='truncate'>{names}</p>
      </div>
    );
  return (
    <div className='space-y-2 rounded-lg border border-white/10 bg-black/15 p-3'>
      <div className='flex flex-wrap items-center justify-between gap-2'>
        <div className='min-w-0'>
          <span className='break-all font-semibold'>
            {engine ? engine.toUpperCase() + ' · ' : ''}
            {new URL(jar).hostname}
          </span>
          <span className='ml-2 text-xs text-zinc-400'>
            {rows.length} 个手机源
          </span>
        </div>
        <span
          className={
            approved ? 'text-xs text-zinc-300' : 'text-xs text-amber-300'
          }
        >
          {approved
            ? approved.restoredKeys
              ? '已恢复部分片源'
              : '已选中'
            : changed
            ? '插件版本已变更，请重新确认'
            : valid
            ? manual !== undefined
              ? '已填写指纹，待确认'
              : '已自动识别，待确认'
            : inspection
            ? '识别未完成'
            : '待识别'}
        </span>
      </div>
      <p className='truncate text-xs text-zinc-400'>{names}</p>
      {(manual === undefined
        ? rows.some((row) => needsNativeLoader(row, inspection))
        : manualNative) && (
        <p className='text-xs text-amber-300'>
          此包中部分线路依赖原生组件，手机可能无法启动。建议优先选择普通点播源。
        </p>
      )}
      {scripts && (
        <p className='text-xs text-zinc-400'>
          需要支持 JS 的新版 Android 客户端。脚本仅在手机隔离进程中运行。
        </p>
      )}
      {!valid && manual === undefined && (
        <div className='flex flex-wrap items-center gap-2'>
          {inspection && 'error' in inspection && (
            <span className='text-xs text-amber-300'>{inspection.error}</span>
          )}
          <button
            type='button'
            className='rounded-md border border-white/15 px-2 py-1 text-xs'
            onClick={onInspect}
          >
            {inspection ? '重新识别' : '识别插件'}
          </button>
        </div>
      )}
      <p className='break-all text-xs leading-5 text-zinc-400'>
        {hosts.length
          ? '允许插件访问 ' + hosts.join('、')
          : '插件联网已关闭。需要联网的源请授权对应域名。'}
      </p>
      {!!suggestions.length && (
        <div className='flex flex-wrap gap-2 text-xs'>
          <span className='text-zinc-400'>可选联网域名</span>
          {suggestions.map((host) => (
            <label key={host} className='break-all'>
              <input
                type='checkbox'
                className='mr-1 accent-red-600'
                checked={hosts.includes(host)}
                onChange={(e) =>
                  updateHosts(
                    (e.target.checked
                      ? [...hosts, host]
                      : hosts.filter((h) => h !== host)
                    ).join(',')
                  )
                }
              />
              {host}
            </label>
          ))}
        </div>
      )}
      <details className='text-xs text-zinc-300'>
        <summary className='cursor-pointer py-1'>高级设置与插件详情</summary>
        <div className='mt-2 space-y-2'>
          <p className='break-all'>{jar}</p>
          <p className='text-amber-300'>
            插件地址和初始化参数会发给有权限的手机，请勿包含密钥或登录信息。
          </p>
          <div className='max-h-32 overflow-auto break-all text-zinc-400'>
            {rows.map((row) => (
              <p key={row.key}>
                {row.name} · {row.phone?.spider} {row.phone?.ext}
              </p>
            ))}
          </div>
          <label className='block'>
            允许插件访问的域名（仅 HTTPS GET，最多 12 个）
            <input
              aria-label={'允许访问的域名 ' + jar}
              placeholder='多个域名用逗号分隔，留空禁止联网'
              className={field + ' mt-1'}
              value={hostText}
              onChange={(e) => updateHosts(e.target.value)}
            />
          </label>
          <label className='block'>
            SHA-256 指纹
            <input
              aria-label={'插件 SHA-256 ' + jar}
              placeholder='可手动填写已审核的 64 位指纹'
              autoComplete='off'
              className={field + ' mt-1 font-mono'}
              value={sha256}
              onChange={(e) =>
                updateManual(e.target.value.trim().toLowerCase())
              }
            />
          </label>
          {manual !== undefined && (
            <button
              type='button'
              className='underline'
              onClick={() => updateManual()}
            >
              {detected ? '恢复自动识别的指纹' : '取消手动填写'}
            </button>
          )}
          <label className='block'>
            使用本地文件计算指纹（不上传，最大 {scripts ? '1' : '8'} MiB）
            <input
              type='file'
              className='mt-2 block w-full'
              onChange={(e) => {
                const file = e.currentTarget.files?.[0];
                e.currentTarget.value = '';
                if (file) void chooseFile(file);
              }}
            />
          </label>
        </div>
      </details>
      {error && (
        <p role='alert' className='text-xs text-red-400'>
          {error}
        </p>
      )}
      {manual !== undefined && !valid && !error && (
        <p className='text-xs text-amber-300'>请填写完整的 64 位十六进制指纹</p>
      )}
      {invalidHost && (
        <p className='text-xs text-amber-300'>
          请填写公网域名，例如 media.example.org，无需填写协议和路径
        </p>
      )}
      {hosts.length > 12 && (
        <p className='text-xs text-amber-300'>最多允许 12 个域名</p>
      )}
      {approved?.restoredKeys && (
        <div className='flex flex-wrap items-center gap-2 text-xs'>
          <span className='text-amber-300'>
            仅恢复已授权的 {approved.restoredKeys.size}{' '}
            个源。请先核对其余片源和初始化参数。
          </span>
          <button
            type='button'
            className='underline'
            onClick={() => onTrust({ sha256, hosts })}
          >
            选中全部关联片源
          </button>
        </div>
      )}
      <label className='flex items-center gap-2 font-medium'>
        <input
          type='checkbox'
          className='accent-red-600'
          disabled={!valid || invalidHost || hosts.length > 12}
          checked={!!approved}
          onChange={(e) =>
            onTrust(e.target.checked ? { sha256, hosts } : undefined)
          }
        />
        {approved?.restoredKeys ? '保留已授权片源' : '选中此版本及关联片源'}
      </label>
    </div>
  );
}
