/* eslint-disable @typescript-eslint/no-explicit-any,no-console */

import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getConfig } from '@/lib/config';
import { db } from '@/lib/db';
import { subscriptionKeys } from '@/lib/tvbox-policy';

export const runtime = 'nodejs';

// 支持的操作类型
type Action =
  | 'add'
  | 'update'
  | 'disable'
  | 'enable'
  | 'delete'
  | 'sort'
  | 'batch_disable'
  | 'batch_enable'
  | 'batch_delete'
  | 'toggle_proxy_mode'
  | 'toggle_special_source'
  | 'set_special_sources'
  | 'set_client_ad_sources'
  | 'update_weight'
  | 'batch_update_weights';

interface BaseBody {
  action?: Action;
}

export async function POST(request: NextRequest) {
  const storageType = process.env.NEXT_PUBLIC_STORAGE_TYPE || 'localstorage';
  if (storageType === 'localstorage') {
    return NextResponse.json(
      {
        error: '不支持本地存储进行管理员配置',
      },
      { status: 400 }
    );
  }

  try {
    const body = (await request.json()) as BaseBody & Record<string, any>;
    const { action } = body;

    const authInfo = getAuthInfoFromCookie(request);
    if (!authInfo || !authInfo.username) {
      return NextResponse.json({ error: 'Unauthorized' }, { status: 401 });
    }
    const username = authInfo.username;

    // 基础校验
    const ACTIONS: Action[] = [
      'add',
      'update',
      'disable',
      'enable',
      'delete',
      'sort',
      'batch_disable',
      'batch_enable',
      'batch_delete',
      'toggle_proxy_mode',
      'toggle_special_source',
      'set_special_sources',
      'set_client_ad_sources',
      'update_weight',
      'batch_update_weights',
    ];
    if (!username || !action || !ACTIONS.includes(action)) {
      return NextResponse.json({ error: '参数格式错误' }, { status: 400 });
    }

    // 获取配置与存储
    const adminConfig = await getConfig();

    // 权限与身份校验
    if (username !== process.env.USERNAME) {
      // 从V2存储中获取用户信息
      const userInfoV2 = await db.getUserInfoV2(username);
      if (!userInfoV2 || userInfoV2.role !== 'admin' || userInfoV2.banned) {
        return NextResponse.json({ error: '权限不足' }, { status: 401 });
      }
    }

    const subscribed = subscriptionKeys(adminConfig);
    if (
      ['add', 'update', 'delete', 'batch_delete'].includes(action) ||
      (body.key && !subscribed.has(body.key))
    ) {
      return NextResponse.json(
        { error: '请在 TVBox 片源中管理订阅' },
        { status: 409 }
      );
    }
    if (
      ['batch_enable', 'batch_disable'].includes(action) &&
      Array.isArray(body.keys) &&
      body.keys.some((key: string) => !subscribed.has(key))
    ) {
      return NextResponse.json({ error: '请先迁移旧源' }, { status: 409 });
    }
    switch (action) {
      case 'disable': {
        const { key } = body as { key?: string };
        if (!key)
          return NextResponse.json({ error: '缺少 key 参数' }, { status: 400 });
        const entry = adminConfig.SourceConfig.find((s) => s.key === key);
        if (!entry)
          return NextResponse.json({ error: '源不存在' }, { status: 404 });
        entry.disabled = true;
        break;
      }
      case 'enable': {
        const { key } = body as { key?: string };
        if (!key)
          return NextResponse.json({ error: '缺少 key 参数' }, { status: 400 });
        const entry = adminConfig.SourceConfig.find((s) => s.key === key);
        if (!entry)
          return NextResponse.json({ error: '源不存在' }, { status: 404 });
        entry.disabled = false;
        break;
      }
      case 'batch_disable': {
        const { keys } = body as { keys?: string[] };
        if (!Array.isArray(keys) || keys.length === 0) {
          return NextResponse.json(
            { error: '缺少 keys 参数或为空' },
            { status: 400 }
          );
        }
        keys.forEach((key) => {
          const entry = adminConfig.SourceConfig.find((s) => s.key === key);
          if (entry) {
            entry.disabled = true;
          }
        });
        break;
      }
      case 'batch_enable': {
        const { keys } = body as { keys?: string[] };
        if (!Array.isArray(keys) || keys.length === 0) {
          return NextResponse.json(
            { error: '缺少 keys 参数或为空' },
            { status: 400 }
          );
        }
        keys.forEach((key) => {
          const entry = adminConfig.SourceConfig.find((s) => s.key === key);
          if (entry) {
            entry.disabled = false;
          }
        });
        break;
      }
      case 'sort': {
        const { order } = body as { order?: string[] };
        if (!Array.isArray(order)) {
          return NextResponse.json(
            { error: '排序列表格式错误' },
            { status: 400 }
          );
        }
        const map = new Map(adminConfig.SourceConfig.map((s) => [s.key, s]));
        const newList: typeof adminConfig.SourceConfig = [];
        order.forEach((k) => {
          const item = map.get(k);
          if (item) {
            newList.push(item);
            map.delete(k);
          }
        });
        // 未在 order 中的保持原顺序
        adminConfig.SourceConfig.forEach((item) => {
          if (map.has(item.key)) newList.push(item);
        });
        adminConfig.SourceConfig = newList;
        break;
      }
      case 'toggle_proxy_mode': {
        const { key } = body as { key?: string };
        if (!key)
          return NextResponse.json({ error: '缺少 key 参数' }, { status: 400 });
        const entry = adminConfig.SourceConfig.find((s) => s.key === key);
        if (!entry)
          return NextResponse.json({ error: '源不存在' }, { status: 404 });
        entry.proxyMode = !entry.proxyMode;
        break;
      }

      case 'toggle_special_source': {
        const { key } = body as { key?: string };
        if (!key)
          return NextResponse.json({ error: '缺少 key 参数' }, { status: 400 });
        const entry = adminConfig.SourceConfig.find((s) => s.key === key);
        if (!entry)
          return NextResponse.json({ error: '源不存在' }, { status: 404 });

        const specialApis = new Set(adminConfig.SpecialSourceApis || []);
        if (specialApis.has(key)) {
          specialApis.delete(key);
        } else {
          specialApis.add(key);
        }
        adminConfig.SpecialSourceApis = Array.from(specialApis).filter((api) =>
          adminConfig.SourceConfig.some((source) => source.key === api)
        );
        break;
      }

      case 'set_special_sources': {
        const { keys } = body as { keys?: string[] };
        if (!Array.isArray(keys)) {
          return NextResponse.json(
            { error: 'keys 参数格式错误' },
            { status: 400 }
          );
        }

        const sourceKeySet = new Set(
          adminConfig.SourceConfig.map((source) => source.key)
        );
        const archived = (adminConfig.SpecialSourceApis || []).filter(
          (key) => !subscribed.has(key)
        );
        adminConfig.SpecialSourceApis = [
          ...archived,
          ...Array.from(new Set(keys)).filter(
            (key) => subscribed.has(key) && sourceKeySet.has(key)
          ),
        ];
        break;
      }

      case 'set_client_ad_sources': {
        const { keys } = body as { keys?: string[] };
        if (!Array.isArray(keys)) {
          return NextResponse.json(
            { error: 'keys 参数格式错误' },
            { status: 400 }
          );
        }

        const sourceKeySet = new Set(
          adminConfig.SourceConfig.map((source) => source.key)
        );
        const archived = (adminConfig.ClientAdSourceApis || []).filter(
          (key) => !subscribed.has(key)
        );
        adminConfig.ClientAdSourceApis = [
          ...archived,
          ...Array.from(new Set(keys)).filter(
            (key) => subscribed.has(key) && sourceKeySet.has(key)
          ),
        ];
        break;
      }
      case 'batch_update_weights': {
        const { weights, order } = body as {
          weights?: Array<{ key?: string; weight?: number }>;
          order?: string[];
        };
        if (!Array.isArray(weights) || weights.length === 0) {
          return NextResponse.json(
            { error: '缺少 weights 参数或为空' },
            { status: 400 }
          );
        }

        if (weights.some((item) => !item?.key || !subscribed.has(item.key))) {
          return NextResponse.json({ error: '请先迁移旧源' }, { status: 409 });
        }
        for (const item of weights) {
          if (!item?.key) {
            return NextResponse.json(
              { error: 'weights 中存在无效 key' },
              { status: 400 }
            );
          }
          if (
            typeof item.weight !== 'number' ||
            item.weight < 0 ||
            item.weight > 100
          ) {
            return NextResponse.json(
              { error: '权重必须是 0-100 之间的数字' },
              { status: 400 }
            );
          }
          const entry = adminConfig.SourceConfig.find(
            (source) => source.key === item.key
          );
          if (!entry) {
            return NextResponse.json(
              { error: `源不存在: ${item.key}` },
              { status: 404 }
            );
          }
          entry.weight = item.weight;
        }

        if (Array.isArray(order)) {
          const map = new Map(
            adminConfig.SourceConfig.map((source) => [source.key, source])
          );
          const newList: typeof adminConfig.SourceConfig = [];
          order.forEach((key) => {
            const item = map.get(key);
            if (item) {
              newList.push(item);
              map.delete(key);
            }
          });
          adminConfig.SourceConfig.forEach((item) => {
            if (map.has(item.key)) newList.push(item);
          });
          adminConfig.SourceConfig = newList;
        }
        break;
      }
      case 'update_weight': {
        const { key, weight } = body as { key?: string; weight?: number };
        if (!key)
          return NextResponse.json({ error: '缺少 key 参数' }, { status: 400 });
        if (weight === undefined || weight === null)
          return NextResponse.json(
            { error: '缺少 weight 参数' },
            { status: 400 }
          );
        if (typeof weight !== 'number' || weight < 0 || weight > 100)
          return NextResponse.json(
            { error: '权重必须是 0-100 之间的数字' },
            { status: 400 }
          );
        const entry = adminConfig.SourceConfig.find((s) => s.key === key);
        if (!entry)
          return NextResponse.json({ error: '源不存在' }, { status: 404 });
        entry.weight = weight;
        break;
      }
      default:
        return NextResponse.json({ error: '未知操作' }, { status: 400 });
    }

    // 持久化到存储
    await db.saveAdminConfig(adminConfig);

    // 清除短剧视频源缓存（因为视频源发生了变动）
    try {
      await db.deleteGlobalValue('duanju');
      console.log('已清除短剧视频源缓存');
    } catch (error) {
      console.error('清除短剧视频源缓存失败:', error);
      // 不影响主流程，继续执行
    }

    // 构建响应数据
    const responseData: Record<string, any> = { ok: true };

    return NextResponse.json(responseData, {
      headers: {
        'Cache-Control': 'no-store',
      },
    });
  } catch (error) {
    console.error('视频源管理操作失败:', error);
    return NextResponse.json(
      {
        error: '视频源管理操作失败',
        details: (error as Error).message,
      },
      { status: 500 }
    );
  }
}
