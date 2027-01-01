package main

import (
	"context"
	"encoding/base64"

	"github.com/egoist/mygo"
)

func dpProtect(ctx context.Context, profile string, data []byte, seal bool) ([]byte, error) {
	var result string
	args := map[string]any{"profile": profile, "seal": seal, "data": base64.StdEncoding.EncodeToString(data)}
	if err := mygo.Native(moonAndroidPlugin).Call(ctx, "dongpianKey", args, &result); err != nil {
		return nil, errDPStorage
	}
	return base64.StdEncoding.DecodeString(result)
}
