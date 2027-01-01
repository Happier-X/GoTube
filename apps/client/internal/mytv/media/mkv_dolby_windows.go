package media

import (
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

type decoderStatus uint8

const (
	decoderUnknown decoderStatus = iota
	decoderMissing
	decoderAvailable
)

// Only a confirmed absence should change track selection.
func (s decoderStatus) playable() bool { return s != decoderMissing }

func init() {
	ac3 := sync.OnceValue(func() decoderStatus {
		return probeDolby(windows.GUID{Data1: 0xe06d802c, Data2: 0xdb46, Data3: 0x11cf, Data4: [8]byte{0xb4, 0xd1, 0, 0x80, 0x5f, 0x6c, 0xbb, 0xea}})
	})
	eac3 := sync.OnceValue(func() decoderStatus {
		return probeDolby(windows.GUID{Data1: 0xa7fb87af, Data2: 0x2d02, Data3: 0x42fb, Data4: [8]byte{0xa4, 0xd4, 5, 0xcd, 0x93, 0x84, 0x3b, 0xdd}})
	})
	systemDecodes = func(codec string) bool {
		switch codec {
		case "A_AC3":
			return ac3().playable()
		case "A_EAC3":
			return eac3().playable()
		}
		return true
	}
}

// IMFActivate inherits the 33 IUnknown and IMFAttributes methods.
type mfObject struct{ vtable *[34]uintptr }

func (o *mfObject) release() {
	syscall.SyscallN(o.vtable[2], uintptr(unsafe.Pointer(o)))
}

func (o *mfObject) decoder() decoderStatus {
	iid := windows.GUID{Data1: 0xbf94c121, Data2: 0x5b05, Data3: 0x4e6f, Data4: [8]byte{0x80, 0, 0xba, 0x59, 0x89, 0x61, 0x41, 0x4d}}
	var transform *mfObject
	hr, _, _ := syscall.SyscallN(o.vtable[33], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&transform)))
	if int32(hr) >= 0 && transform != nil {
		transform.release()
		return decoderAvailable
	}
	// A stale registration can outlive the decoder DLL. Other failures
	// (e.g. transient resource errors) do not establish absence.
	switch uint32(hr) {
	case 0x80040154, 0x8007007e, 0x80070002: // class not registered, module/file not found
		return decoderMissing
	}
	return decoderUnknown
}

func probeDolby(subtype windows.GUID) decoderStatus {
	mf := windows.NewLazySystemDLL("mfplat.dll")
	start, stop, enum := mf.NewProc("MFStartup"), mf.NewProc("MFShutdown"), mf.NewProc("MFTEnumEx")
	if start.Find() != nil || stop.Find() != nil || enum.Find() != nil {
		return decoderUnknown
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && err != syscall.Errno(1) { // S_FALSE also needs CoUninitialize
		return decoderUnknown
	}
	defer windows.CoUninitialize()
	if hr, _, _ := start.Call(0x00020070, 0); int32(hr) < 0 {
		return decoderUnknown
	}
	defer stop.Call()

	const flags = 0x1 | 0x2 | 0x4 | 0x40 // sync, async, hardware, sort and filter
	input := struct{ major, sub windows.GUID }{
		windows.GUID{Data1: 0x73647561, Data3: 0x10, Data4: [8]byte{0x80, 0, 0, 0xaa, 0, 0x38, 0x9b, 0x71}}, subtype,
	}
	var list **mfObject
	var count uint32
	var hr uintptr
	// MFT_CATEGORY_AUDIO_DECODER is passed by value. Windows x64 takes
	// an aligned copy by address, ARM64 takes two argument registers.
	const lo, hi = 0x4559ef7a9ea73fb4, 0xc726048f9d715d8d
	category := [2]uint64{lo, hi}
	switch runtime.GOARCH {
	case "amd64":
		var buf [31]byte
		base := unsafe.Pointer(&buf[0])
		p := unsafe.Add(base, -uintptr(base)&15)
		*(*[2]uint64)(p) = category
		hr, _, _ = enum.Call(uintptr(p), flags, uintptr(unsafe.Pointer(&input)), 0, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&count)))
	case "arm64":
		hr, _, _ = enum.Call(uintptr(category[0]), uintptr(category[1]), flags, uintptr(unsafe.Pointer(&input)), 0, uintptr(unsafe.Pointer(&list)), uintptr(unsafe.Pointer(&count)))
	default:
		return decoderUnknown
	}
	if int32(hr) < 0 || list == nil && count != 0 {
		return decoderUnknown
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(list))
	result := decoderMissing
	for _, obj := range unsafe.Slice(list, count) {
		if obj == nil {
			if result != decoderAvailable {
				result = decoderUnknown
			}
			continue
		}
		if result != decoderAvailable {
			if status := obj.decoder(); status != decoderMissing {
				result = status
			}
		}
		obj.release()
	}
	return result
}
