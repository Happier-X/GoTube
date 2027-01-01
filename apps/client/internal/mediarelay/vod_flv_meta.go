// Adapted from MyDouyin b832a7eb internal/media/flv.go (Apache-2.0).
// GoTube retains only the AMF0 fields needed for seeking.
package mediarelay

import (
	"encoding/binary"
	"math"
)

type vodFLVMeta struct {
	duration         float64
	times, positions []float64
}

type vodAMF struct {
	b    []byte
	meta vodFLVMeta
}

func (a *vodAMF) take(n int) []byte {
	if n < 0 || n > len(a.b) {
		a.b = nil
		return nil
	}
	b := a.b[:n]
	a.b = a.b[n:]
	return b
}

func (a *vodAMF) str() string {
	n := a.take(2)
	if n == nil {
		return ""
	}
	return string(a.take(int(binary.BigEndian.Uint16(n))))
}

func parseVODFLVMeta(b []byte) vodFLVMeta {
	a := vodAMF{b: b}
	if len(b) > 0 && a.take(1)[0] == 2 && a.str() == "onMetaData" && a.value(0, "") {
		return a.meta
	}
	return vodFLVMeta{}
}

// Only descend into named fields at the expected level. Skip unrelated
// properties without constructing maps or allocating from untrusted counts.
func (a *vodAMF) value(depth int, name string) bool {
	if depth > 8 || len(a.b) == 0 {
		return false
	}
	kind := a.take(1)[0]
	switch kind {
	case 0:
		b := a.take(8)
		if b == nil {
			return false
		}
		if depth == 1 && name == "duration" {
			a.meta.duration = math.Float64frombits(binary.BigEndian.Uint64(b))
		}
	case 1:
		return a.take(1) != nil
	case 2:
		a.str()
		return a.b != nil
	case 3, 8:
		// ECMA arrays carry an advisory count before the object properties.
		if kind == 8 {
			a.take(4)
		}
		for len(a.b) > 0 {
			key := a.str()
			if len(a.b) == 0 {
				return false
			}
			if key == "" && a.b[0] == 9 {
				a.take(1)
				return true
			}
			if depth > 0 && name != "keyframes" {
				key = ""
			}
			if !a.value(depth+1, key) {
				return false
			}
		}
		return false
	case 5, 6:
	case 10:
		n := a.take(4)
		if n == nil {
			return false
		}
		count := binary.BigEndian.Uint32(n)
		if count > 100000 || int(count) > len(a.b) {
			return false
		}
		if depth == 2 && (name == "times" || name == "filepositions") {
			if int(count) > len(a.b)/9 {
				return false
			}
			values := make([]float64, count)
			for i := range values {
				b := a.take(9)
				if b[0] != 0 {
					return false
				}
				values[i] = math.Float64frombits(binary.BigEndian.Uint64(b[1:]))
			}
			if name == "times" {
				a.meta.times = values
			} else {
				a.meta.positions = values
			}
		} else {
			for range count {
				if !a.value(depth+1, "") {
					return false
				}
			}
		}
	case 11:
		return a.take(10) != nil
	case 12:
		n := a.take(4)
		return n != nil && a.take(int(binary.BigEndian.Uint32(n))) != nil
	default:
		return false
	}
	return true
}
