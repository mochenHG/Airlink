package main

import (
	"bytes"
	"context"
	"embed"
	"errors"
	"fmt"
	"image"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

//go:embed resources/ocr/*.dll resources/ocr/LICENSE resources/ocr/ThirdPartyNotices.txt
var ocrRuntimeFiles embed.FS

// Indices of the functions in the append-only OrtApi table, from the bundled
// ONNX Runtime 1.29 onnxruntime_c_api.h. OrtApiBase.GetApi checks the ABI first.
const (
	ortGetErrorMessage       = 2
	ortCreateEnv             = 3
	ortDisableTelemetry      = 6
	ortCreateSession         = 7
	ortRun                   = 9
	ortCreateSessionOptions  = 10
	ortDisableCpuMemArena    = 19
	ortSetGraphOptimization  = 23
	ortSetIntraOpThreads     = 24
	ortSetInterOpThreads     = 25
	ortInputName             = 36
	ortOutputName            = 37
	ortCreateRunOptions      = 39
	ortTerminateRun          = 46
	ortCreateTensor          = 48
	ortTensorData            = 51
	ortElementType           = 60
	ortDimensionCount        = 61
	ortDimensions            = 62
	ortTypeAndShape          = 65
	ortAllocatorFree         = 76
	ortDefaultAllocator      = 78
	ortReleaseEnv            = 92
	ortReleaseStatus         = 93
	ortReleaseSession        = 95
	ortReleaseValue          = 96
	ortReleaseRunOptions     = 97
	ortReleaseShape          = 99
	ortReleaseSessionOptions = 100

	ortFloat32    = 1
	ortAPIVersion = 29
)

type ocrRuntime struct {
	fn             [ortReleaseSessionOptions + 1]uintptr
	env, allocator uintptr
}

type ocrSession struct {
	api                           *ocrRuntime
	handle, inputName, outputName uintptr
}

// These return values are addresses owned by the loaded DLL, never Go objects.
func ortNativePointer[T any](address uintptr) *T {
	return *(**T)(unsafe.Pointer(&address))
}

// All OrtStatus* calls finish synchronously. Keep pointer arguments live and off
// the movable goroutine stack across the extra Go frame that checks the status.
//
//go:uintptrescapes
func (a *ocrRuntime) call(index int, args ...uintptr) error {
	status, _, _ := syscall.SyscallN(a.fn[index], args...)
	if status == 0 {
		return nil
	}
	defer syscall.SyscallN(a.fn[ortReleaseStatus], status)
	message, _, _ := syscall.SyscallN(a.fn[ortGetErrorMessage], status)
	return errors.New(windows.BytePtrToString(ortNativePointer[byte](message)))
}

// Each process loads only a complete, verified copy of the embedded runtime.
// A concurrent first launch may have already replaced the same file.
func installOCRFile(dir, name string) error {
	want, err := ocrRuntimeFiles.ReadFile("resources/ocr/" + name)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	matches := func() bool {
		got, err := os.ReadFile(path)
		return err == nil && bytes.Equal(got, want)
	}
	if matches() {
		return nil
	}
	tmp, err := os.CreateTemp(dir, ".ocr-*.part")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(want)
	if err = tmp.Close(); err != nil {
		return err
	}
	if writeErr != nil {
		return writeErr
	}
	if err = os.Rename(tmp.Name(), path); err != nil && !matches() {
		return err
	}
	return nil
}

func openOCRRuntime(ocrDir string) (*ocrRuntime, error) {
	dir, err := filepath.Abs(filepath.Join(ocrDir, "onnxruntime-1.29.0-x64"))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	for _, name := range []string{"LICENSE", "ThirdPartyNotices.txt", "onnxruntime_providers_shared.dll", "onnxruntime.dll"} {
		if err := installOCRFile(dir, name); err != nil {
			return nil, err
		}
	}
	dll, err := windows.LoadLibraryEx(filepath.Join(dir, "onnxruntime.dll"), 0,
		windows.LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR|windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
	if err != nil {
		return nil, fmt.Errorf("ONNX Runtime (Microsoft Visual C++ x64): %w", err)
	}
	a := new(ocrRuntime)
	ready := false
	defer func() {
		if !ready {
			if a.env != 0 {
				syscall.SyscallN(a.fn[ortReleaseEnv], a.env)
			}
			windows.FreeLibrary(dll)
		}
	}()
	getBase, err := windows.GetProcAddress(dll, "OrtGetApiBase")
	if err != nil {
		return nil, err
	}
	base, _, _ := syscall.SyscallN(getBase)
	if base == 0 {
		return nil, errors.New("ONNX Runtime: missing API base")
	}
	table, _, _ := syscall.SyscallN(*ortNativePointer[uintptr](base), ortAPIVersion)
	if table == 0 {
		return nil, errors.New("ONNX Runtime: incompatible C API")
	}
	a.fn = *ortNativePointer[[ortReleaseSessionOptions + 1]uintptr](table)
	id := []byte("Airlink OCR\x00")
	if err := a.call(ortCreateEnv, 3, uintptr(unsafe.Pointer(&id[0])), uintptr(unsafe.Pointer(&a.env))); err != nil {
		return nil, err
	}
	if err := a.call(ortDisableTelemetry, a.env); err != nil {
		return nil, err
	}
	if err := a.call(ortDefaultAllocator, uintptr(unsafe.Pointer(&a.allocator))); err != nil {
		return nil, err
	}
	// The environment and DLL live for the process lifetime. Model sessions are
	// independent and can be dropped when the user switches OCR languages.
	ready = true
	return a, nil
}

func (a *ocrRuntime) newSession(path string) (*ocrSession, error) {
	model, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var opts uintptr
	if err = a.call(ortCreateSessionOptions, uintptr(unsafe.Pointer(&opts))); err != nil {
		return nil, err
	}
	defer syscall.SyscallN(a.fn[ortReleaseSessionOptions], opts)
	if err = a.call(ortSetGraphOptimization, opts, 2); err != nil {
		return nil, err
	}
	if err = a.call(ortSetIntraOpThreads, opts, 2); err != nil {
		return nil, err
	}
	if err = a.call(ortSetInterOpThreads, opts, 1); err != nil {
		return nil, err
	}
	// Avoid keeping the largest screen selection's temporary memory indefinitely.
	if err = a.call(ortDisableCpuMemArena, opts); err != nil {
		return nil, err
	}
	s := &ocrSession{api: a}
	if err = a.call(ortCreateSession, a.env, uintptr(unsafe.Pointer(model)), opts,
		uintptr(unsafe.Pointer(&s.handle))); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	if err = a.call(ortInputName, s.handle, 0, a.allocator, uintptr(unsafe.Pointer(&s.inputName))); err == nil {
		err = a.call(ortOutputName, s.handle, 0, a.allocator, uintptr(unsafe.Pointer(&s.outputName)))
	}
	if err != nil {
		s.close()
		return nil, err
	}
	return s, nil
}

func (s *ocrSession) close() {
	if s == nil {
		return
	}
	for _, name := range []uintptr{s.inputName, s.outputName} {
		if name != 0 {
			s.api.call(ortAllocatorFree, s.api.allocator, name)
		}
	}
	syscall.SyscallN(s.api.fn[ortReleaseSession], s.handle)
}

func (s *ocrSession) run(ctx context.Context, src *image.RGBA, consume func([]int64, []float32) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	a := s.api
	width, height := src.Rect.Dx(), src.Rect.Dy()
	shape := [...]int64{1, 3, int64(height), int64(width)}
	var input, output, opts uintptr
	if err := a.call(ortCreateTensor, a.allocator, uintptr(unsafe.Pointer(&shape[0])), 4,
		ortFloat32, uintptr(unsafe.Pointer(&input))); err != nil {
		return err
	}
	defer syscall.SyscallN(a.fn[ortReleaseValue], input)
	var data *float32
	if err := a.call(ortTensorData, input, uintptr(unsafe.Pointer(&data))); err != nil {
		return err
	}
	// All selected PP-OCR models expect planar BGR normalized to [-1, 1].
	plane := width * height
	tensor := unsafe.Slice(data, 3*plane)
	for i := 0; i < plane; i++ {
		tensor[i] = float32(src.Pix[4*i+2])/127.5 - 1
		tensor[i+plane] = float32(src.Pix[4*i+1])/127.5 - 1
		tensor[i+2*plane] = float32(src.Pix[4*i])/127.5 - 1
	}
	if err := a.call(ortCreateRunOptions, uintptr(unsafe.Pointer(&opts))); err != nil {
		return err
	}
	defer syscall.SyscallN(a.fn[ortReleaseRunOptions], opts)
	stopped := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(stopped)
		a.call(ortTerminateRun, opts)
	})
	err := a.call(ortRun, s.handle, opts, uintptr(unsafe.Pointer(&s.inputName)), uintptr(unsafe.Pointer(&input)),
		1, uintptr(unsafe.Pointer(&s.outputName)), 1, uintptr(unsafe.Pointer(&output)))
	if !stop() {
		<-stopped // Don't free the RunOptions while the cancellation callback is running.
	}
	if output != 0 {
		defer syscall.SyscallN(a.fn[ortReleaseValue], output)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		return err
	}
	return a.readOutput(output, consume)
}

func (a *ocrRuntime) readOutput(value uintptr, consume func([]int64, []float32) error) error {
	var info, rank uintptr
	if err := a.call(ortTypeAndShape, value, uintptr(unsafe.Pointer(&info))); err != nil {
		return err
	}
	defer syscall.SyscallN(a.fn[ortReleaseShape], info)
	var element uint32
	if err := a.call(ortElementType, info, uintptr(unsafe.Pointer(&element))); err != nil {
		return err
	}
	if err := a.call(ortDimensionCount, info, uintptr(unsafe.Pointer(&rank))); err != nil {
		return err
	}
	if element != ortFloat32 || rank < 3 || rank > 4 {
		return errors.New("OCR: unsupported output tensor")
	}
	shape := make([]int64, rank)
	if err := a.call(ortDimensions, info, uintptr(unsafe.Pointer(&shape[0])), rank); err != nil {
		return err
	}
	count := int64(1)
	for _, d := range shape {
		if d <= 0 || d > (1<<28)/count {
			return errors.New("OCR: invalid output size")
		}
		count *= d
	}
	var data *float32
	if err := a.call(ortTensorData, value, uintptr(unsafe.Pointer(&data))); err != nil {
		return err
	}
	// consume is synchronous. The caller releases the native tensor on return.
	return consume(shape, unsafe.Slice(data, count))
}
