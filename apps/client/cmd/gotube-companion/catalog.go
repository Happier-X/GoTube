package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/lounge"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

type catalogConfig struct {
	Subscriptions []lounge.Subscription `json:"subscriptions"`
	Sites         []struct {
		ID     string `json:"id"`
		Name   string `json:"name"`
		Spider string `json:"spider"`
		SHA256 string `json:"sha256"`
		Ext    string `json:"ext"`
	} `json:"sites"`
}

var (
	validID     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,100}$`)
	validClass  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,127}$`)
	validDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

func configure(dir string, cat *lounge.Catalog) (func(), error) {
	cfg := catalogConfig{}
	f, err := os.Open(filepath.Join(dir, "catalog.json"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if err != nil || len(data) > 1<<20 || json.Unmarshal(data, &cfg) != nil || len(cfg.Sites) > 100 || len(cfg.Subscriptions) > 1000 {
		return nil, errors.New("invalid catalog.json")
	}
	for _, sub := range cfg.Subscriptions {
		if !lounge.PublicURL(sub.URL) || strings.Contains(sub.URL, "?") || len(sub.Name) > 256 {
			return nil, errors.New("invalid public subscription")
		}
	}
	cat.Subscriptions = func() []lounge.Subscription { return cfg.Subscriptions }
	if len(cfg.Sites) == 0 {
		return func() {}, nil
	}
	engineDir := filepath.Join(dir, "engine")
	if f, err := os.Stat(filepath.Join(engineDir, "companion-service.jar")); err != nil || !f.Mode().IsRegular() || f.Size() == 0 {
		return nil, errors.New("missing engine/companion-service.jar")
	}
	engine, dialogs := tvbox.NewManagedEngine(engineDir)
	cat.Dialogs = dialogs
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		_ = engine.Close()
		return nil, err
	}
	mux := http.NewServeMux()
	server := &http.Server{Handler: mux, ReadHeaderTimeout: 3 * time.Second, IdleTimeout: 20 * time.Second}
	go func() { _ = server.Serve(ln) }()
	cleanup := func() { _ = server.Close(); _ = engine.Close() }
	ok := false
	defer func() {
		if !ok {
			cleanup()
		}
	}()
	assets := map[string]string{}
	seen := map[string]bool{}
	for i, grant := range cfg.Sites {
		if !validID.MatchString(grant.ID) || seen[grant.ID] || !validClass.MatchString(grant.Spider) || !validDigest.MatchString(grant.SHA256) || len(grant.Ext) > 16384 || grant.Name == "" || len(grant.Name) > 256 {
			return nil, fmt.Errorf("invalid site %d", i+1)
		}
		seen[grant.ID] = true
		uri := assets[grant.SHA256]
		if uri == "" {
			if len(assets) >= 16 {
				return nil, errors.New("too many JARs")
			}
			uri, err = serveJar(dir, ln.Addr().String(), grant.SHA256, mux)
			if err != nil {
				return nil, err
			}
			assets[grant.SHA256] = uri
		}
		site := tvbox.Site{Type: tvbox.SiteSpider, Key: grant.ID, Name: grant.Name, API: "csp_" + grant.Spider, Jar: uri, Ext: grant.Ext}
		reader := tvbox.NewSpiderReader(func(ctx context.Context, op, value, flag string) (string, error) {
			return engine.Invoke(ctx, site, op, value, flag)
		})
		cat.Sources = append(cat.Sources, lounge.Source{ID: grant.ID, Name: grant.Name, Site: site, Open: func(context.Context) (*tvbox.Client, error) { return reader, nil }})
	}
	ok = true
	return cleanup, nil
}

// Keep validated bytes immutable until shutdown. The JVM only receives a
// local capability URL, never a path or an address supplied by the TV.
func serveJar(dir, host, sum string, mux *http.ServeMux) (string, error) {
	f, err := os.Open(filepath.Join(dir, "jars", sum+".jar"))
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, (8<<20)+1))
	if err != nil || len(b) == 0 || len(b) > 8<<20 || fmt.Sprintf("%x", sha256.Sum256(b)) != sum {
		return "", errors.New("invalid JAR size or SHA-256")
	}
	path := "/" + rand.Text() + "/" + sum + ".jar"
	mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
		if r.Host != host || r.Header.Get("Origin") != "" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/java-archive")
		w.Header().Set("Cache-Control", "no-store")
		http.ServeContent(w, r, path, time.Time{}, bytes.NewReader(b))
	})
	return (&url.URL{Scheme: "http", Host: host, Path: path}).String(), nil
}
