/* eslint-disable @typescript-eslint/no-explicit-any,no-console */

import { NextRequest, NextResponse } from 'next/server';

import { getAuthInfoFromCookie } from '@/lib/auth';
import { getAvailableApiSites, getConfig } from '@/lib/config';
import { searchFromApi } from '@/lib/downstream';
import { remoteSearch, searchDeadline } from '@/lib/server/search-plan';
import { EPISODE_RESPONSE_HEADERS } from '@/lib/episode-freshness';
import { searchScript } from '@/lib/server/search-scripts';
import { listEnabledSourceScripts } from '@/lib/source-script';
import { yellowWords } from '@/lib/yellow';

export const runtime = 'nodejs';

export async function GET(request: NextRequest) {
  const authInfo = getAuthInfoFromCookie(request);
  if (!authInfo || !authInfo.username) {
    return NextResponse.json({ error: 'Unauthorized' }, { status: 401 });
  }

  const { searchParams } = new URL(request.url);
  const query = searchParams.get('q');
  const specialOnly = searchParams.get('special') === '1';

  if (!query) {
    return NextResponse.json(
      { results: [] },
      {
        headers: {
          ...EPISODE_RESPONSE_HEADERS,
        },
      }
    );
  }

  const config = await getConfig();
  const { sites: apiSites, scripts } = remoteSearch(
    await getAvailableApiSites(authInfo.username, specialOnly),
    searchParams
  );

  // 创建权重映射表
  const weightMap = new Map<string, number>();
  config.SourceConfig.forEach(source => {
    weightMap.set(source.key, source.weight ?? 0);
  });

  // 添加超时控制和错误处理，避免慢接口拖累整体响应
  const searchPromises = apiSites.map((site) =>
    searchDeadline(searchFromApi(site, query, searchParams.get('refresh') === '1')).catch((err) => {
      console.warn(`搜索失败 ${site.name}:`, err.message);
      return []; // 返回空数组而不是抛出错误
    })
  );

  const scriptSummaries = scripts ? await listEnabledSourceScripts() : [];
  const scriptPromises = scriptSummaries.map((script) =>
    searchScript(script, query, specialOnly).catch((error) => {
      console.error('[Search] 脚本搜索失败', script.name, error);
      return [];
    })
  );

  try {
    const allResults = await Promise.all([
      ...searchPromises,
      ...scriptPromises,
    ]);

    // 添加安全检查，确保即使某个结果处理出错也不影响其他结果
    const apiResults = allResults.slice(0, searchPromises.length);
    const scriptResults = allResults.slice(searchPromises.length);

    const apiResultsFlat = apiResults.filter(Array.isArray).flat();
    const scriptResultsFlat = scriptResults.filter(Array.isArray).flat();

    let flattenedResults = [...apiResultsFlat, ...scriptResultsFlat];

    flattenedResults = flattenedResults.map((result) => ({
      ...result,
      weight: result.weight ?? (weightMap.get(result.source) ?? 0),
    }));

    if (!config.SiteConfig.DisableYellowFilter) {
      flattenedResults = flattenedResults.filter((result) => {
        const typeName = result.type_name || '';
        return !yellowWords.some((word: string) => typeName.includes(word));
      });
    }

    // 按权重降序排序
    flattenedResults.sort((a, b) => {
      const weightA = a.weight ?? 0;
      const weightB = b.weight ?? 0;
      return weightB - weightA;
    });


    if (flattenedResults.length === 0) {
      // no cache if empty
      return NextResponse.json({ results: [] }, { status: 200 });
    }

    return NextResponse.json(
      { results: flattenedResults },
      {
        headers: {
          ...EPISODE_RESPONSE_HEADERS,
        },
      }
    );
  } catch (error) {
    console.error('[Search] 搜索结果处理失败:', error);
    return NextResponse.json({ error: '搜索失败' }, { status: 500 });
  }
}
