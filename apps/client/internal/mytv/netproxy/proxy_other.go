// Ported from MyDouyin ce63a428cf4f (Apache-2.0). GoTube adapted internal imports. See ../NOTICE.
//go:build (!darwin || ios) && !windows && (!linux || android)

package netproxy

func readSystemProxies() systemProxies { return systemProxies{} }
