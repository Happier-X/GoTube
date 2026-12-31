package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

// Keep grants and approved JARs outside the replaceable engine directory.
func desktopGrantDir() string {
	if root := os.Getenv("GOTUBE_T3_DIR"); root != "" {
		if filepath.IsAbs(root) && len(root) > 2 && root[1] == ':' {
			return root
		}
		return ""
	}
	dir, err := os.UserConfigDir()
	if err != nil || !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, "GoTube", "tvbox")
}

type engineManager struct {
	client  *tvbox.Client
	api     *apiClient
	custom  bool
	mu      sync.Mutex
	checked time.Time
	latest  string
}

func newEngineManager(api *apiClient) (*engineManager, *desktopEngine) {
	root := desktopGrantDir()
	if root == "" {
		return nil, nil
	}
	custom := os.Getenv("GOTUBE_T3_DIR") != ""
	dir := root
	if !custom {
		dir = filepath.Join(root, "engine")
	}
	rpc, client := tvbox.NewManagedEngine(dir)
	m := &engineManager{client: client, api: api, custom: custom}
	e := readDesktopGrants(api.base, root)
	if e == nil {
		e = &desktopEngine{root: root, site: api.base, urls: make(map[string]string)}
	}
	e.rpc, e.manager = rpc, m
	e.drpy = readDrpyGrants(root, api.base)
	return m, e
}

func (m *engineManager) status() tvbox.CompanionStatus { return m.client.CompanionStatus() }
func (m *engineManager) ready() bool {
	st := m.status()
	return st.Installed && st.JavaPath != ""
}

func (m *engineManager) run(ctx context.Context, op, source string, progress func(int64, int64)) (string, error) {
	if !m.mu.TryLock() {
		return "", errors.New("引擎正在执行其他操作")
	}
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	switch op {
	case "check":
		if time.Since(m.checked) > 6*time.Hour {
			latest, err := m.client.CompanionLatestVersion(ctx)
			if err != nil || latest == "" {
				return "", errors.New("暂时无法获取官方引擎版本")
			}
			m.latest, m.checked = latest, time.Now()
		}
		if v := m.status().PackageVersion; v == "" {
			return "官方版本 " + m.latest, nil
		} else if tvbox.CompareEngineVersion(v, m.latest) < 0 {
			return "可更新到 " + m.latest, nil
		}
		return "引擎已是最新版本", nil
	case "install":
		if m.custom {
			return "", errors.New("自管引擎目录不支持覆盖安装")
		}
		if _, err := m.client.InstallCompanion(ctx, source, progress); err != nil {
			return "", errors.New("安装失败，请检查网络、磁盘空间及安装包是否与官方清单一致")
		}
		m.checked = time.Time{}
		m.api.resetSpiderPlan()
		if !m.ready() {
			return "已安装，请配置 Java 运行环境", nil
		}
		return "引擎已安装，授权片源可按需启动", nil
	case "start":
		if _, err := m.client.StartCompanion(ctx); err != nil {
			return "", errors.New("启动失败，请检查引擎和 Java 环境")
		}
		return "引擎已启动", nil
	case "stop":
		if err := m.client.StopCompanion(); err != nil {
			return "", errors.New("引擎未能正常停止")
		}
		return "已停止，使用授权片源时会重新启动", nil
	case "reset":
		if err := m.client.ResetCompanion(ctx); err != nil {
			return "", errors.New("重置失败，请重启引擎")
		}
		m.api.resetSpiderPlan()
		return "已重置已加载的站点", nil
	}
	return "", errors.New("不支持的引擎操作")
}
