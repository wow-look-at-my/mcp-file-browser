// stream_cosmo_arm64.go holds callbackInfo.

package watch

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"
)

const (
	streamSinceNow  = ^uintptr(0)
	streamNoDefer   = 0x2
	streamFiles     = 0x10
	encodingUTF8    = 0x08000100
	coreServices    = "/System/Library/Frameworks/CoreServices.framework/CoreServices"
	streamFlags     = streamNoDefer | streamFiles
	streamNoLatency = 0.0
)

// callbackInfo is what streamCallback reads. The offsets are known to stream_cosmo_arm64.s.
type callbackInfo struct {
	fd, strlen, write uintptr
}

// createCall holds the arguments of FSEventStreamCreate for createStream.
type createCall struct {
	args    [6]uintptr
	fn      uintptr
	latency float64
}

// These run on a C stack and must not be called from Go.
func streamCallback()
func createStream()
func doNothing()

// These return the addresses of the functions above.
func streamCallbackPC() uintptr
func createStreamPC() uintptr
func doNothingPC() uintptr

// startStream reports every change below paths. The callback writes each event
// to fd.
func startStream(paths [2]string, fd int) (stop func(), err error) {
	lib := runtime.CosmoDarwinLibrary(coreServices)
	if lib == 0 {
		return nil, errors.New("CoreServices does not load")
	}
	var missing error
	symbol := func(name string) uintptr {
		p := runtime.CosmoDarwinSymbol(lib, name)
		if p == 0 {
			missing = fmt.Errorf("CoreServices has no %s", name)
		}
		return p
	}
	info := &callbackInfo{fd: uintptr(fd), strlen: symbol("strlen"), write: symbol("write")}
	newString, newArray, arrayCallbacks, release := symbol("CFStringCreateWithCString"), symbol("CFArrayCreate"), symbol("kCFTypeArrayCallBacks"), symbol("CFRelease")
	newQueue, onQueue, freeQueue := symbol("dispatch_queue_create"), symbol("dispatch_sync_f"), symbol("dispatch_release")
	create, setQueue, start := symbol("FSEventStreamCreate"), symbol("FSEventStreamSetDispatchQueue"), symbol("FSEventStreamStart")
	halt, invalidate, freeStream := symbol("FSEventStreamStop"), symbol("FSEventStreamInvalidate"), symbol("FSEventStreamRelease")
	if missing != nil {
		return nil, missing
	}

	texts := new([len(paths)]uintptr)
	for i, p := range paths {
		text := append([]byte(p), 0)
		texts[i] = runtime.CosmoDarwinCall(newString, 0, uintptr(unsafe.Pointer(&text[0])), encodingUTF8)
		if texts[i] == 0 {
			return nil, fmt.Errorf("%q is not a valid path", p)
		}
	}
	array := runtime.CosmoDarwinCall(newArray, 0, uintptr(unsafe.Pointer(texts)), uintptr(len(texts)), arrayCallbacks)
	for _, t := range texts {
		runtime.CosmoDarwinCall(release, t)
	}

	var pin runtime.Pinner // C keeps the address of info, and reads context through call.
	pin.Pin(info)
	context := &[5]uintptr{1: uintptr(unsafe.Pointer(info))}
	pin.Pin(context)
	call := &createCall{
		args: [6]uintptr{0, streamCallbackPC(), uintptr(unsafe.Pointer(context)), array, streamSinceNow, streamFlags},
		fn:   create, latency: streamNoLatency,
	}
	stream := runtime.CosmoDarwinCall(createStreamPC(), uintptr(unsafe.Pointer(call)))
	runtime.CosmoDarwinCall(release, array)
	if stream == 0 {
		pin.Unpin()
		return nil, errors.New("FSEventStreamCreate failed")
	}
	queue := runtime.CosmoDarwinCall(newQueue, 0, 0)
	runtime.CosmoDarwinCall(setQueue, stream, queue)
	started := uint8(runtime.CosmoDarwinCall(start, stream)) != 0
	stop = func() {
		if started {
			runtime.CosmoDarwinCall(halt, stream)
		}
		runtime.CosmoDarwinCall(invalidate, stream)
		runtime.CosmoDarwinCall(freeStream, stream)
		// A callback can still run. The queue is serial, so this call waits for it.
		runtime.CosmoDarwinCall(onQueue, queue, 0, doNothingPC())
		runtime.CosmoDarwinCall(freeQueue, queue)
		pin.Unpin()
	}
	if !started {
		stop()
		return nil, errors.New("FSEventStreamStart failed")
	}
	return stop, nil
}
