package main

import (
	"syscall"
	"time"
	"unsafe"
)

// Slots from Windows SDK mfmediaengine.h, including the three IUnknown methods.
const (
	mfRelease     = 2
	mfGetBuffered = 11 // IMFMediaEngine
	mfRangeLength = 3  // IMFMediaTimeRange
	mfRangeStart  = 4
	mfRangeEnd    = 5
)

func mfMethod(object uintptr, slot int) uintptr {
	ptr := *(*unsafe.Pointer)(unsafe.Pointer(&object))
	table := *(*unsafe.Pointer)(ptr)
	return *(*uintptr)(unsafe.Add(table, uintptr(slot)*unsafe.Sizeof(object)))
}

// The player owns the engine. GetBuffered returns a new snapshot with a
// separate COM reference. Never count data beyond a hole after a seek.
func mfBufferedUntil(engine uintptr, position time.Duration) time.Duration {
	if engine == 0 {
		return 0
	}
	var ranges uintptr
	hr, _, _ := syscall.SyscallN(mfMethod(engine, mfGetBuffered), engine, uintptr(unsafe.Pointer(&ranges)))
	if int32(hr) < 0 || ranges == 0 {
		return 0
	}
	defer syscall.SyscallN(mfMethod(ranges, mfRelease), ranges)
	n, _, _ := syscall.SyscallN(mfMethod(ranges, mfRangeLength), ranges)
	for i := uintptr(0); i < min(n, 128); i++ {
		var start, end float64
		hr, _, _ = syscall.SyscallN(mfMethod(ranges, mfRangeStart), ranges, i, uintptr(unsafe.Pointer(&start)))
		if int32(hr) < 0 || start > position.Seconds() {
			break
		}
		hr, _, _ = syscall.SyscallN(mfMethod(ranges, mfRangeEnd), ranges, i, uintptr(unsafe.Pointer(&end)))
		if int32(hr) < 0 {
			break
		}
		if start <= position.Seconds() && position.Seconds() < end {
			return time.Duration(end * float64(time.Second))
		}
	}
	return 0
}
