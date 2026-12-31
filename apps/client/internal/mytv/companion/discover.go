// Ported from MyDouyin ce63a428cf4f (Apache-2.0). GoTube adapted internal imports. See ../NOTICE.
package companion

import (
	"encoding/binary"
	"net"
	"sort"
)

const maxUnicastSubnets = 2

func isLANIPv4(ip net.IP) bool {
	ip4 := ip.To4()
	return ip4 != nil && !ip4.IsLoopback() && !ip4.IsLinkLocalUnicast() && ip4.IsPrivate()
}

func lanIPPriority(ip4 net.IP) int {
	switch {
	case ip4[0] == 192 && ip4[1] == 168:
		return 0
	case ip4[0] == 10:
		return 1
	default:
		return 2
	}
}

func UnicastTargets(ifs []LANInterface) []net.IP {
	var nets []*net.IPNet
	for _, ifc := range ifs {
		nets = append(nets, ifc.IPv4...)
	}
	return subnetUnicastTargets(nets, maxUnicastSubnets)
}

func subnetUnicastTargets(nets []*net.IPNet, maxSubnets int) []net.IP {
	if maxSubnets <= 0 {
		return nil
	}
	type cand struct {
		ip4   net.IP
		mask  net.IPMask
		base  uint32
		bcast uint32
	}
	var cands []cand
	for _, n := range nets {
		if n == nil {
			continue
		}
		ip4 := n.IP.To4()
		if !isLANIPv4(ip4) {
			continue
		}
		ones, bits := n.Mask.Size()
		if bits != 32 || ones < 24 || ones >= 32 {
			continue
		}
		mask := n.Mask
		if len(mask) == 16 {
			mask = mask[12:]
		}
		m32 := binary.BigEndian.Uint32(mask)
		ip32 := binary.BigEndian.Uint32(ip4)
		base := ip32 & m32
		bcast := base | ^m32
		cands = append(cands, cand{ip4: ip4, mask: mask, base: base, bcast: bcast})
	}
	sort.Slice(cands, func(i, j int) bool {
		pi, pj := lanIPPriority(cands[i].ip4), lanIPPriority(cands[j].ip4)
		if pi != pj {
			return pi < pj
		}
		return cands[i].base < cands[j].base
	})

	type subnetKey struct{ base, bcast uint32 }
	seenSubnet := map[subnetKey]struct{}{}
	var out []net.IP
	subnets := 0
	for _, c := range cands {
		key := subnetKey{base: c.base, bcast: c.bcast}
		if _, dup := seenSubnet[key]; dup {
			continue
		}
		seenSubnet[key] = struct{}{}
		self := binary.BigEndian.Uint32(c.ip4)
		for cur := c.base + 1; cur < c.bcast; cur++ {
			if cur == self {
				continue
			}
			ip := make(net.IP, 4)
			binary.BigEndian.PutUint32(ip, cur)
			out = append(out, ip)
		}
		subnets++
		if subnets >= maxSubnets {
			break
		}
	}
	return out
}
