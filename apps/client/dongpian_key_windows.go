package main

import (
	"context"

	"github.com/Happier-X/MoonTVPlus/apps/client/internal/mytv/securestore"
)

func dpProtect(_ context.Context, profile string, data []byte, seal bool) ([]byte, error) {
	store := securestore.DPAPI("GoTube.Dongpian.v1." + profile)
	if seal {
		return store.Protect(data)
	}
	return store.Unprotect(data)
}
