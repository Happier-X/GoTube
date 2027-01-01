// Package lounge connects a paired GoTube TV to one user's local catalog.
// It exposes neither the engine RPC endpoint nor the user's account session.
package lounge

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/atomicfile"
)

type Device struct {
	ID     string    `json:"id"`
	Name   string    `json:"name"`
	Paired time.Time `json:"paired"`
}

type Server struct {
	Addr, Fingerprint string
	http              *http.Server
	stop              context.CancelFunc
	catalog           *Catalog
	slots             chan struct{}
	mediaSlots        chan struct{}
	mu                sync.Mutex
	file              string
	devices           map[string]Device
	code              string
	expiry            time.Time
	attempts          int
}

func identity(dir string) (tls.Certificate, error) {
	path := filepath.Join(dir, "identity.pem")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			return tls.Certificate{}, err
		}
		now := time.Now()
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(now.UnixNano()), Subject: pkix.Name{CommonName: "GoTube TV"},
			NotBefore: now.Add(-24 * time.Hour), NotAfter: now.AddDate(10, 0, 0),
			KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
		if err != nil {
			return tls.Certificate{}, err
		}
		secret, err := x509.MarshalPKCS8PrivateKey(key)
		if err != nil {
			return tls.Certificate{}, err
		}
		data = append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: secret})...)
		if err = atomicfile.Write(path, data, 0600); err != nil {
			return tls.Certificate{}, err
		}
	} else if err != nil {
		return tls.Certificate{}, err
	}
	return tls.X509KeyPair(data, data)
}

func Start(dir, addr string, catalog *Catalog) (*Server, error) {
	if dir == "" || catalog == nil || catalog.Watch == nil {
		return nil, errors.New("缺少伴侣配置")
	}
	cert, err := identity(dir)
	if err != nil {
		return nil, err
	}
	s := &Server{catalog: catalog, slots: make(chan struct{}, 6), mediaSlots: make(chan struct{}, 8), Fingerprint: fmt.Sprintf("%X", sha256.Sum256(cert.Certificate[0])),
		file: filepath.Join(dir, "devices.json"), devices: map[string]Device{}}
	if b, err := os.ReadFile(s.file); err == nil {
		if json.Unmarshal(b, &s.devices) != nil || s.devices == nil {
			return nil, errors.New("配对记录不可用")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	s.Addr = ln.Addr().String()
	ctx, stop := context.WithCancel(context.Background())
	s.stop = stop
	s.http = &http.Server{Handler: s, BaseContext: func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 100 * time.Second,
		IdleTimeout: 40 * time.Second, MaxHeaderBytes: 8 << 10}
	go func() {
		_ = s.http.Serve(tls.NewListener(ln, &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}}))
	}()
	return s, nil
}

func (s *Server) Close() {
	s.catalog.mu.Lock()
	s.catalog.closed = true
	s.catalog.stopLoginLocked("")
	s.catalog.mu.Unlock()
	s.stop()
	_ = s.http.Close()
	s.catalog.closeMedia()
	_ = s.catalog.Watch.Flush()
}

func (s *Server) NewCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	n, err := rand.Int(rand.Reader, big.NewInt(100000000))
	if err != nil {
		return ""
	}
	s.code = fmt.Sprintf("%08d", n)
	s.expiry = time.Now().Add(3 * time.Minute)
	s.attempts = 0
	return s.code
}

func (s *Server) DisplayFingerprint() string {
	var parts []string
	for i := 0; i < len(s.Fingerprint); i += 8 {
		parts = append(parts, s.Fingerprint[i:i+8])
	}
	return strings.Join(parts, " ")
}

func (s *Server) Code() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.attempts >= 5 || time.Now().After(s.expiry) {
		return ""
	}
	return s.code
}

func (s *Server) Devices() []Device {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Device, 0, len(s.devices))
	for _, v := range s.devices {
		out = append(out, v)
	}
	return out
}

func (s *Server) persist(next map[string]Device) error {
	raw, err := json.Marshal(next)
	if err == nil {
		err = atomicfile.Write(s.file, raw, 0600)
	}
	if err == nil {
		s.devices = next
	}
	return err
}

func (s *Server) Revoke(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	next := maps.Clone(s.devices)
	for k, d := range next {
		if d.ID == id {
			delete(next, k)
		}
	}
	if err := s.persist(next); err != nil {
		return err
	}
	s.catalog.mu.Lock()
	s.catalog.stopLoginLocked(id)
	if session := s.catalog.lists[id]; session != nil {
		session.stopRelay()
	}
	delete(s.catalog.lists, id)
	s.catalog.mu.Unlock()
	return nil
}

func digest(token string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(token))) }

func (s *Server) pair(code, name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	name = strings.TrimSpace(name)
	if len(s.devices) >= 16 || s.code == "" || s.attempts >= 5 || time.Now().After(s.expiry) {
		return ""
	}
	s.attempts++
	if s.code != code || name == "" || len(name) > 120 || strings.ContainsAny(name, "\r\n\t") {
		return ""
	}
	token := rand.Text()
	next := maps.Clone(s.devices)
	next[digest(token)] = Device{ID: rand.Text(), Name: name, Paired: time.Now()}
	if s.persist(next) != nil {
		return ""
	}
	s.code = ""
	return token
}

func (s *Server) device(auth string) Device {
	token, ok := strings.CutPrefix(auth, "Bearer ")
	if !ok || token == "" {
		return Device{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.devices[digest(token)]
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	fail := func(code int) { w.WriteHeader(code); _, _ = io.WriteString(w, "{}") }
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	ip := net.ParseIP(host)
	if r.TLS == nil || r.Header.Get("Origin") != "" || (!ip.IsLoopback() && !ip.IsPrivate()) {
		fail(403)
		return
	}
	if r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, mediaPath) {
		s.serveMedia(w, r)
		return
	}
	if r.Method != http.MethodPost {
		fail(403)
		return
	}
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		fail(429)
		return
	}
	var q request
	b, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16384))
	if err != nil || json.Unmarshal(b, &q) != nil {
		fail(400)
		return
	}
	if r.URL.Path == "/v1/pair" {
		token := s.pair(q.Code, q.Name)
		if token == "" {
			fail(403)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"token": token})
		return
	}
	auth := r.Header.Get("Authorization")
	dev := s.device(auth)
	if dev.ID == "" {
		fail(401)
		return
	}
	if r.URL.Path == "/v1/unpair" {
		if s.Revoke(dev.ID) != nil {
			fail(500)
			return
		}
		_, _ = io.WriteString(w, "{}")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	result, err := s.catalog.call(ctx, r.URL.Path, q, dev.ID)
	if s.device(auth).ID != dev.ID {
		fail(401)
		return
	}
	if err != nil {
		fail(422)
		return
	}
	_ = json.NewEncoder(w).Encode(result)
}
