// Command gotube-companion hosts a headless LAN catalog for Android TV.
package main

import (
	"bufio"
	"context"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/lounge"
	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/tvbox"
)

func main() {
	dir := flag.String("data", "/data", "persistent private data directory")
	config := flag.String("config", "/config", "read-only catalog and JAR directory")
	addr := flag.String("listen", "0.0.0.0:9979", "LAN listen address")
	flag.Parse()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, *dir, *config, *addr, os.Stdin, os.Stdout); err != nil {
		log.Fatal(err)
	}
}

func run(ctx context.Context, dir, config, addr string, in io.Reader, out io.Writer) error {
	cat := &lounge.Catalog{Watch: tvbox.NewStore(filepath.Join(dir, "watch"))}
	closeEngine, err := configure(config, cat)
	if err != nil {
		return err
	}
	defer closeEngine()
	srv, err := lounge.Start(dir, addr, cat)
	if err != nil {
		return err
	}
	defer srv.Close()
	fmt.Fprintf(out, "GoTube TV %s · %d sites\nSHA-256 %s\nCommands: pair, list, revoke <id>\n", srv.Addr, len(cat.Sources), srv.DisplayFingerprint())
	commands := make(chan string)
	go func() {
		scanner := bufio.NewScanner(in)
		for scanner.Scan() {
			select {
			case commands <- strings.TrimSpace(scanner.Text()):
			case <-ctx.Done():
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return nil
		case cmd := <-commands:
			switch {
			case cmd == "pair":
				fmt.Fprintln(out, "Pairing code (3 minutes):", srv.NewCode())
			case cmd == "list":
				for _, d := range srv.Devices() {
					fmt.Fprintf(out, "%s %q %s\n", d.ID, d.Name, d.Paired)
				}
			case strings.HasPrefix(cmd, "revoke "):
				if err := srv.Revoke(strings.TrimSpace(strings.TrimPrefix(cmd, "revoke "))); err != nil {
					fmt.Fprintln(out, "Cannot save device list")
				} else {
					fmt.Fprintln(out, "Device removed")
				}
			default:
				fmt.Fprintln(out, "Commands: pair, list, revoke <id>")
			}
		}
	}
}
