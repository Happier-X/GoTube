// Ported from MyDouyin ce63a428cf4f (Apache-2.0). GoTube adapted internal imports. See ../NOTICE.
//go:build !windows && (!darwin || ios)

package securestore

// system is nil: Android and iOS hand the core a key (core.Config), and Linux
// has a key store only on some desktops, which may ask to be unlocked at every
// start.
func system() Sealer { return nil }
