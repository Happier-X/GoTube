// Ported from MyDouyin ce63a428cf4f (Apache-2.0). GoTube adapted internal imports. See ../NOTICE.
//go:build !linux

package companion

import "errors"

// ifconfIfaces is Linux's (and Android's) fallback; net.Interfaces works elsewhere.
func ifconfIfaces() ([]LANInterface, error) { return nil, errors.ErrUnsupported }
