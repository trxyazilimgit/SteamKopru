package main

import (
	"fmt"
	"syscall"
	"unsafe"
)

// Minimal waveOut (winmm) player for mono 16-bit PCM: a ring of small
// buffers that the caller refills as Windows finishes playing them.

const (
	waveMapper    = 0xFFFFFFFF
	whdrDone      = 0x1
	waveHdrSize   = 48 // WAVEHDR on amd64
	memCommit     = 0x1000
	memReserve    = 0x2000
	memRelease    = 0x8000
	pageReadWrite = 0x04
)

var (
	winmm    = syscall.NewLazyDLL("winmm.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	user32   = syscall.NewLazyDLL("user32.dll")

	procWaveOutOpen      = winmm.NewProc("waveOutOpen")
	procWaveOutPrepare   = winmm.NewProc("waveOutPrepareHeader")
	procWaveOutUnprepare = winmm.NewProc("waveOutUnprepareHeader")
	procWaveOutWrite     = winmm.NewProc("waveOutWrite")
	procWaveOutReset     = winmm.NewProc("waveOutReset")
	procWaveOutClose     = winmm.NewProc("waveOutClose")
	procVirtualAlloc     = kernel32.NewProc("VirtualAlloc")
	procVirtualFree      = kernel32.NewProc("VirtualFree")
	procGetAsyncKeyState = user32.NewProc("GetAsyncKeyState")

	procWaveOutNumDevs = winmm.NewProc("waveOutGetNumDevs")
	procWaveOutCaps    = winmm.NewProc("waveOutGetDevCapsW")
	procWaveInNumDevs  = winmm.NewProc("waveInGetNumDevs")
	procWaveInCaps     = winmm.NewProc("waveInGetDevCapsW")
	procWaveInOpen     = winmm.NewProc("waveInOpen")
	procWaveInPrepare  = winmm.NewProc("waveInPrepareHeader")
	procWaveInUnprep   = winmm.NewProc("waveInUnprepareHeader")
	procWaveInAdd      = winmm.NewProc("waveInAddBuffer")
	procWaveInStart    = winmm.NewProc("waveInStart")
	procWaveInReset    = winmm.NewProc("waveInReset")
	procWaveInClose    = winmm.NewProc("waveInClose")
)

// ---------- devices ----------

// devNames lists device names (szPname at offset 8 of WAVE*CAPSW).
func devNames(num, caps *syscall.LazyProc, size int) []string {
	n, _, _ := num.Call()
	var out []string
	for i := uintptr(0); i < n; i++ {
		buf := make([]byte, size)
		if r, _, _ := caps.Call(i, uintptr(unsafe.Pointer(&buf[0])), uintptr(size)); r != 0 {
			out = append(out, fmt.Sprintf("Cihaz %d", i+1))
			continue
		}
		name := unsafe.Slice((*uint16)(unsafe.Pointer(&buf[8])), 32)
		out = append(out, syscall.UTF16ToString(name))
	}
	return out
}

func outputDevices() []string { return devNames(procWaveOutNumDevs, procWaveOutCaps, 84) }
func inputDevices() []string  { return devNames(procWaveInNumDevs, procWaveInCaps, 80) }

// deviceID finds a device by name; the default device if it's gone (device
// numbers change when headsets are plugged in, names don't).
func deviceID(names []string, name string) uintptr {
	for i, n := range names {
		if n == name {
			return uintptr(i)
		}
	}
	return waveMapper
}

// mappedFlag: WAVE_MAPPED lets Windows convert our 24 kHz mono to whatever a
// chosen device really takes (virtual devices often only do 48 kHz stereo).
func mappedFlag(dev uintptr) uintptr {
	if dev == waveMapper {
		return 0
	}
	return 0x0004 // WAVE_MAPPED
}

func waveFormat(rate uint32) [18]byte {
	var f [18]byte // WAVEFORMATEX, mono 16-bit PCM
	put16 := func(o int, v uint16) { f[o], f[o+1] = byte(v), byte(v>>8) }
	put32 := func(o int, v uint32) { put16(o, uint16(v)); put16(o+2, uint16(v>>16)) }
	put16(0, 1)
	put16(2, 1)
	put32(4, rate)
	put32(8, rate*2)
	put16(12, 2)
	put16(14, 16)
	return f
}

// ---------- capture ----------

type waveIn struct {
	h       uintptr
	mem     uintptr
	n, next int
	samples int
}

// openWaveIn starts recording from a device in small buffers.
func openWaveIn(dev uintptr, rate uint32, buffers, samplesPerBuf int) (*waveIn, error) {
	f := waveFormat(rate)
	w := &waveIn{n: buffers, samples: samplesPerBuf}
	if r, _, _ := procWaveInOpen.Call(uintptr(unsafe.Pointer(&w.h)), dev, uintptr(unsafe.Pointer(&f[0])), 0, 0, mappedFlag(dev)); r != 0 {
		return nil, fmt.Errorf("mikrofon açılamadı (hata %d). Takılı ve başka program tarafından kilitlenmemiş mi?", r)
	}
	size := uintptr(buffers * (waveHdrSize + samplesPerBuf*2))
	w.mem, _, _ = procVirtualAlloc.Call(0, size, memCommit|memReserve, pageReadWrite)
	if w.mem == 0 {
		procWaveInClose.Call(w.h)
		return nil, fmt.Errorf("ses belleği ayrılamadı")
	}
	for i := 0; i < buffers; i++ {
		hdr := w.hdr(i)
		*(*uintptr)(unsafe.Pointer(hdr)) = w.data(i)
		*(*uint32)(unsafe.Pointer(hdr + 8)) = uint32(samplesPerBuf * 2)
		procWaveInPrepare.Call(w.h, hdr, waveHdrSize)
		procWaveInAdd.Call(w.h, hdr, waveHdrSize)
	}
	procWaveInStart.Call(w.h)
	return w, nil
}

func (w *waveIn) hdr(i int) uintptr  { return w.mem + uintptr(i*waveHdrSize) }
func (w *waveIn) data(i int) uintptr { return w.mem + uintptr(w.n*waveHdrSize+i*w.samples*2) }

// read hands every finished buffer, in order, to fn and queues it again.
func (w *waveIn) read(fn func([]int16)) {
	for {
		hdr := w.hdr(w.next)
		flags := (*uint32)(unsafe.Pointer(hdr + 24))
		if *flags&whdrDone == 0 {
			return
		}
		got := int(*(*uint32)(unsafe.Pointer(hdr + 12))) / 2
		if got > 0 {
			fn(append([]int16(nil), unsafe.Slice((*int16)(unsafe.Pointer(w.data(w.next))), got)...))
		}
		*flags &^= whdrDone
		procWaveInAdd.Call(w.h, hdr, waveHdrSize)
		w.next = (w.next + 1) % w.n
	}
}

func (w *waveIn) close() {
	procWaveInReset.Call(w.h)
	for i := 0; i < w.n; i++ {
		procWaveInUnprep.Call(w.h, w.hdr(i), waveHdrSize)
	}
	procWaveInClose.Call(w.h)
	procVirtualFree.Call(w.mem, 0, memRelease)
}

type waveOut struct {
	h       uintptr
	mem     uintptr // headers + sample buffers, outside the Go heap
	n       int
	samples int // per buffer
}

// openWaveOut opens an output device (waveMapper = Windows default).
// Buffers start out queued with silence.
func openWaveOut(dev uintptr, rate uint32, buffers, samplesPerBuf int) (*waveOut, error) {
	f := waveFormat(rate)
	w := &waveOut{n: buffers, samples: samplesPerBuf}
	if r, _, _ := procWaveOutOpen.Call(uintptr(unsafe.Pointer(&w.h)), dev, uintptr(unsafe.Pointer(&f[0])), 0, 0, mappedFlag(dev)); r != 0 {
		return nil, fmt.Errorf("ses çıkışı açılamadı (hata %d). Hoparlör/kulaklık bağlı mı?", r)
	}
	size := uintptr(buffers * (waveHdrSize + samplesPerBuf*2))
	w.mem, _, _ = procVirtualAlloc.Call(0, size, memCommit|memReserve, pageReadWrite)
	if w.mem == 0 {
		procWaveOutClose.Call(w.h)
		return nil, fmt.Errorf("ses belleği ayrılamadı")
	}
	for i := 0; i < buffers; i++ {
		hdr := w.hdr(i)
		*(*uintptr)(unsafe.Pointer(hdr)) = w.data(i)
		*(*uint32)(unsafe.Pointer(hdr + 8)) = uint32(samplesPerBuf * 2)
		procWaveOutPrepare.Call(w.h, hdr, waveHdrSize)
		procWaveOutWrite.Call(w.h, hdr, waveHdrSize)
	}
	return w, nil
}

func (w *waveOut) hdr(i int) uintptr { return w.mem + uintptr(i*waveHdrSize) }

func (w *waveOut) data(i int) uintptr {
	return w.mem + uintptr(w.n*waveHdrSize+i*w.samples*2)
}

// refill calls fill for every buffer Windows has finished with and queues it
// again; returns how many were refilled.
func (w *waveOut) refill(fill func([]int16)) int {
	done := 0
	for i := 0; i < w.n; i++ {
		flags := (*uint32)(unsafe.Pointer(w.hdr(i) + 24))
		if *flags&whdrDone == 0 {
			continue
		}
		fill(unsafe.Slice((*int16)(unsafe.Pointer(w.data(i))), w.samples))
		*flags &^= whdrDone
		procWaveOutWrite.Call(w.h, w.hdr(i), waveHdrSize)
		done++
	}
	return done
}

func (w *waveOut) close() {
	procWaveOutReset.Call(w.h)
	for i := 0; i < w.n; i++ {
		procWaveOutUnprepare.Call(w.h, w.hdr(i), waveHdrSize)
	}
	procWaveOutClose.Call(w.h)
	procVirtualFree.Call(w.mem, 0, memRelease)
}

// keyDown reports whether a key / mouse button is held, system-wide.
func keyDown(vk int) bool {
	r, _, _ := procGetAsyncKeyState.Call(uintptr(vk))
	return r&0x8000 != 0
}
