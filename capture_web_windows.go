package main

import (
	"bytes"
	"errors"
	"fmt"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

var (
	webCreateStream  = windows.NewLazySystemDLL("ole32.dll").NewProc("CreateStreamOnHGlobal")
	webCaptureIID, _ = windows.GUIDFromString("{697E05E9-3D8F-45FA-96F4-8FFE1EDEDAF5}")
	webUnknownIID, _ = windows.GUIDFromString("{00000000-0000-0000-C000-000000000046}")
	webCaptureVtbl   = [...]uintptr{
		syscall.NewCallback((*webCapture).query),
		syscall.NewCallback((*webCapture).addRef),
		syscall.NewCallback((*webCapture).release),
		syscall.NewCallback((*webCapture).invoke),
	}
	// COM holds native pointers. Keep the Go objects reachable and pinned
	// until WebView2 releases its last reference, including on cancellation.
	pendingWebCaptures sync.Map
)

// ICoreWebView2CapturePreviewCompletedHandler. Only the vtable is read by COM.
type webCapture struct {
	vtbl     *[4]uintptr
	refs     atomic.Int32
	once     sync.Once
	stream   *edge.IStream
	path     string
	finished func(error)
}

func (h *webCapture) query(iid *windows.GUID, out **webCapture) uintptr {
	if out == nil || iid == nil {
		return uintptr(windows.E_POINTER)
	}
	*out = nil
	if *iid != webUnknownIID && *iid != webCaptureIID {
		return uintptr(windows.E_NOINTERFACE)
	}
	h.addRef()
	*out = h
	return 0
}

func (h *webCapture) addRef() uintptr { return uintptr(h.refs.Add(1)) }

func (h *webCapture) release() uintptr {
	n := h.refs.Add(-1)
	if n == 0 {
		h.once.Do(func() { go h.finished(errors.New("WebView2 closed before capture completed")) })
		_ = h.stream.Release()
		p, _ := pendingWebCaptures.LoadAndDelete(h)
		p.(*runtime.Pinner).Unpin()
	}
	return uintptr(n)
}

func (h *webCapture) invoke(hr uintptr) uintptr {
	h.once.Do(func() {
		if int32(hr) < 0 {
			go h.finished(fmt.Errorf("WebView2 CapturePreview: HRESULT 0x%08X", uint32(hr)))
			return
		}
		// Finish COM work on its apartment, but keep the file I/O and the
		// completion callback outside the browser's event dispatch.
		data, err := readWebCapture(h.stream)
		go func() {
			if err == nil {
				_, err = png.DecodeConfig(bytes.NewReader(data))
			}
			if err == nil {
				err = os.MkdirAll(filepath.Dir(h.path), 0755)
			}
			if err == nil {
				err = os.WriteFile(h.path, data, 0644)
			}
			h.finished(err)
		}()
	})
	return 0
}

// edge.IStream exposes Read but not Seek. Obtain the exact logical byte
// length rather than using the allocation size of the backing HGLOBAL.
func readWebCapture(stream *edge.IStream) ([]byte, error) {
	const seekSlot = 5 // IUnknown, ISequentialStream::{Read,Write}, IStream::Seek
	seek := (*(**[seekSlot + 1]uintptr)(unsafe.Pointer(stream)))[seekSlot]
	var size uint64
	for _, origin := range []uintptr{io.SeekEnd, io.SeekStart} {
		var result *uint64
		if origin == io.SeekEnd {
			result = &size
		}
		hr, _, _ := syscall.SyscallN(seek, uintptr(unsafe.Pointer(stream)), 0, origin, uintptr(unsafe.Pointer(result)))
		if int32(hr) < 0 {
			return nil, fmt.Errorf("IStream.Seek: HRESULT 0x%08X", uint32(hr))
		}
	}
	if size == 0 || size > 128<<20 {
		return nil, fmt.Errorf("invalid WebView2 PNG length %d", size)
	}
	data := make([]byte, int(size))
	_, err := io.ReadFull(stream, data)
	return data, err
}

// captureWeb runs on the WebView2 UI thread. finished runs asynchronously
// and may post a message to that thread without nesting a COM message loop.
func captureWeb(sender *edge.ICoreWebView2, path string, finished func(error)) {
	if sender == nil {
		go finished(errors.New("WebView2 capture requires an active page"))
		return
	}
	var stream *edge.IStream
	hr, _, _ := webCreateStream.Call(0, 1, uintptr(unsafe.Pointer(&stream))) // free HGLOBAL on release
	if int32(hr) < 0 || stream == nil {
		go finished(fmt.Errorf("CreateStreamOnHGlobal: HRESULT 0x%08X", uint32(hr)))
		return
	}
	h := &webCapture{vtbl: &webCaptureVtbl, stream: stream, path: path, finished: finished}
	h.addRef()
	pin := new(runtime.Pinner)
	pin.Pin(h)
	pendingWebCaptures.Store(h, pin)
	defer h.release()

	// The edge wrapper keeps ICoreWebView2's vtable private. CapturePreview
	// follows ExecuteScript in the original, stable ICoreWebView2 interface.
	const captureSlot, formatPNG = 30, 0
	capture := (*(**[captureSlot + 1]uintptr)(unsafe.Pointer(sender)))[captureSlot]
	hr, _, _ = syscall.SyscallN(capture, uintptr(unsafe.Pointer(sender)), formatPNG,
		uintptr(unsafe.Pointer(stream)), uintptr(unsafe.Pointer(h)))
	if int32(hr) < 0 {
		h.invoke(hr)
	}
}
