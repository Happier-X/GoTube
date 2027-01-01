import { createHash } from 'crypto';
import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getConfig } from '@/lib/config';
import {
  approvePhoneRows,
  loadBox,
  localPreview,
  markDuplicates,
  mergeBox,
} from '@/lib/server/box-config';
import { publicHttp } from '@/lib/server/box-http';
import { pastedSubscription } from '@/lib/server/box-paste';
import { inspectPhonePlugins, streamBoxPreview } from '@/lib/server/box-plugin';
import { refreshBox, saveBoxConfig } from '@/lib/server/box-subscription';
import { checkBoxRow } from '@/lib/server/box-vod';
import { localBox, pastedBox, phoneApi } from '@/lib/tvbox';

export const runtime = 'nodejs';

export async function POST(request: NextRequest) {
  const user = getAuthInfoFromCookie(request)?.username;
  if (!user || user !== process.env.USERNAME)
    return NextResponse.json({ error: '仅站长可管理订阅' }, { status: 403 });
  if (
    (process.env.NEXT_PUBLIC_STORAGE_TYPE || 'localstorage') === 'localstorage'
  )
    return NextResponse.json({ error: '需要数据库存储模式' }, { status: 400 });
  if (!request.headers.get('content-type')?.startsWith('application/json'))
    return NextResponse.json({ error: '需要 JSON 请求' }, { status: 415 });
  try {
    const {
      action,
      url: raw,
      text,
      name,
      ua,
      auto,
      keys,
      version,
      pins,
      rowKey,
    } = await request.json();
    if (
      name !== undefined &&
      (typeof name !== 'string' || name.length > 120 || /[\r\n]/.test(name))
    )
      throw new Error('名称不能超过 120 个字符');
    if (
      ua !== undefined &&
      (typeof ua !== 'string' || !/^[\x20-\x7e]{1,256}$/.test(ua))
    )
      throw new Error('User-Agent 仅支持最多 256 个可打印英文字符');
    const options = {
      ...(name?.trim() && { name: name.trim() }),
      ...(ua?.trim() && { ua: ua.trim() }),
    };
    const paste =
      text === undefined ? undefined : pastedSubscription(text, options.name);
    if (paste && !['preview', 'import'].includes(action))
      throw new Error('粘贴配置仅支持添加');
    const local = !paste && raw === localBox;
    const url =
      paste?.url ??
      (local
        ? localBox
        : action === 'remove' && typeof raw === 'string' && pastedBox(raw)
        ? raw
        : publicHttp(raw));
    if (!url) throw new Error('请输入有效的公网 HTTP 或 HTTPS 订阅地址');
    if (local && !['preview', 'check', 'import', 'remove'].includes(action))
      throw new Error('本地列表不支持远程更新');
    if (['preview', 'import', 'check', 'inspect'].includes(action)) {
      const savedUA =
        !local && !paste && !options.ua
          ? (await getConfig()).TVBoxSubscriptions?.find((s) => s.url === url)
              ?.ua
          : undefined;
      const remote = local
        ? undefined
        : paste?.preview ?? (await loadBox(url, options.ua || savedUA));
      const cfg = await getConfig();
      const preview = markDuplicates(remote ?? localPreview(cfg), cfg, url);
      const digest = createHash('sha256')
        .update(JSON.stringify(preview))
        .digest('hex');
      if (
        action === 'preview' &&
        request.headers.get('accept') === 'application/x-ndjson' &&
        preview.rows.some((row) => row.phone)
      ) {
        return streamBoxPreview(preview, digest);
      }
      if (action === 'preview')
        return NextResponse.json(
          {
            ...preview,
            version: digest,
            inspections: await inspectPhonePlugins(preview),
          },
          { headers: { 'Cache-Control': 'no-store' } }
        );
      if (digest !== version) throw new Error('订阅内容已变化，请重新预览');
      if (action === 'inspect') {
        if (typeof rowKey !== 'string' || !rowKey)
          throw new Error('缺少插件标识');
        return NextResponse.json(
          { inspections: await inspectPhonePlugins(preview, rowKey) },
          { headers: { 'Cache-Control': 'no-store' } }
        );
      }
      if (
        !Array.isArray(keys) ||
        !keys.length ||
        keys.length > 1000 ||
        keys.some(
          (k) =>
            !preview.rows.some(
              (row) =>
                row.key === k &&
                (!row.reason || (action === 'import' && row.phone))
            )
        )
      )
        throw new Error('请勾选可用源');
      if (action === 'check') {
        if (keys.length > 6) throw new Error('每批最多检测六个源');
        const checks = await Promise.all(
          preview.rows.filter((row) => keys.includes(row.key)).map(checkBoxRow)
        );
        return NextResponse.json({ checks: Object.fromEntries(checks) });
      }
      const approved = approvePhoneRows(preview, keys, pins);
      await saveBoxConfig(
        mergeBox(cfg, url, preview, keys, auto === true, false, approved, {
          ...(paste && {
            name: preview.rows.find((row) => keys.includes(row.key))?.name,
          }),
          ...options,
          ...(paste?.playlist && { playlist: paste.playlist }),
        })
      );
    } else {
      const cfg = await getConfig();
      const subs = cfg.TVBoxSubscriptions || [];
      const sub = subs.find((s) => s.url === url);
      if (!sub) throw new Error('订阅不存在');
      if (action === 'refresh') await refreshBox(url);
      else if (action === 'remove') {
        const keys = new Set(sub.keys);
        const detach = <T extends { key: string; tvboxKey?: string }>(
          source: T
        ) => {
          if (!source.tvboxKey || !keys.has(source.key)) return source;
          const copy = { ...source };
          delete copy.tvboxKey;
          return copy;
        };
        await saveBoxConfig({
          ...cfg,
          SourceConfig: cfg.SourceConfig.filter(
            (s) => !(s.api === phoneApi + s.key && sub.android?.[s.key])
          ).map(detach),
          LiveConfig: cfg.LiveConfig?.map(detach),
          TVBoxSubscriptions: subs.filter((s) => s.url !== url),
        });
      } else if (action === 'toggle')
        await saveBoxConfig({
          ...cfg,
          TVBoxSubscriptions: subs.map((s) =>
            s.url === url ? { ...s, auto: auto === true } : s
          ),
        });
      else throw new Error('未知操作');
    }
    return NextResponse.json({ success: true });
  } catch (error) {
    const message =
      error instanceof Error && /^[\u4e00-\u9fff]/.test(error.message)
        ? error.message
        : '无法读取订阅，请检查网络和地址';
    return NextResponse.json({ error: message }, { status: 400 });
  }
}
