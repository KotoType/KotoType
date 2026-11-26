package audio

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/winapi"
)

// Windows Voice Capture DSP (CLSID_CWMAudioAEC, wmcodecdsp.dll): built-in
// software Acoustic Echo Cancellation (AEC) + noise suppression + AGC.
// Captures from the microphone and system render loopback simultaneously and
// outputs clean 16 kHz mono 16-bit PCM.

var (
	clsidWMAudioAEC = windows.GUID{Data1: 0x745057c7, Data2: 0xf353, Data3: 0x4f2d, Data4: [8]byte{0xa7, 0xee, 0x58, 0x43, 0x44, 0x77, 0x73, 0x0e}}
	iidMediaObject  = windows.GUID{Data1: 0xd8ad0f58, Data2: 0x5494, Data3: 0x4102, Data4: [8]byte{0x97, 0xc5, 0xec, 0x79, 0x8e, 0x59, 0xbc, 0xf4}}
	iidMediaBuffer  = windows.GUID{Data1: 0x59eff8b9, Data2: 0x938c, Data3: 0x4a26, Data4: [8]byte{0x82, 0xf2, 0x95, 0xcb, 0x84, 0xcd, 0xc8, 0x37}}
	iidPropStore    = windows.GUID{Data1: 0x886d8eeb, Data2: 0x8cf2, Data3: 0x4446, Data4: [8]byte{0x8d, 0x02, 0xcd, 0xba, 0x1d, 0xbd, 0xcf, 0x99}}

	mediaTypeAudio     = windows.GUID{Data1: 0x73647561, Data2: 0x0000, Data3: 0x0010, Data4: [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	mediaSubtypePCM    = windows.GUID{Data1: 0x00000001, Data2: 0x0000, Data3: 0x0010, Data4: [8]byte{0x80, 0x00, 0x00, 0xaa, 0x00, 0x38, 0x9b, 0x71}}
	formatWaveFormatEx = windows.GUID{Data1: 0x05589f81, Data2: 0xc356, Data3: 0x11ce, Data4: [8]byte{0xbf, 0x01, 0x00, 0xaa, 0x00, 0x55, 0x59, 0x5a}}

	aecPropFmtID = windows.GUID{Data1: 0x6f52c567, Data2: 0x0360, Data3: 0x4bd2, Data4: [8]byte{0x96, 0x17, 0xcc, 0xbf, 0x14, 0x21, 0xc9, 0x39}}
)

type propKey struct {
	fmtid windows.GUID
	pid   uint32
}

// IMediaObject and IPropertyStore vtable slots verified against Windows SDK.
const (
	propSetValue         = 6  // IPropertyStore::SetValue
	dmoSetOutputType     = 9  // IMediaObject::SetOutputType
	dmoAllocResources    = 18 // IMediaObject::AllocateStreamingResources
	dmoFreeResources     = 19 // IMediaObject::FreeStreamingResources
	dmoProcessOutput     = 22 // IMediaObject::ProcessOutput
	dmoOutputDataPending = 0x01000000
	clientGetMixFormat   = 8 // IAudioClient::GetMixFormat
)

type dmoMediaType struct {
	MajorType           windows.GUID
	Subtype             windows.GUID
	FixedSizeSamples    int32
	TemporalCompression int32
	SampleSize          uint32
	FormatType          windows.GUID
	Unk                 uintptr
	FormatSize          uint32
	_                   uint32
	Format              unsafe.Pointer
}

type dmoOutputBuffer struct {
	Buffer    unsafe.Pointer
	Status    uint32
	_         uint32
	Timestamp int64
	Length    int64
}

// propVariantI4 builds a PROPVARIANT holding a VT_I4 (3) or VT_BOOL (11) value.
func setPropI4(store *winapi.Object, pid uint32, vt uint16, val int32) error {
	key := propKey{fmtid: aecPropFmtID, pid: pid}
	var pv struct {
		VT  uint16
		_   [6]byte
		Val int32
		_   [12]byte
	}
	pv.VT = vt
	pv.Val = val
	if hr := store.Call(propSetValue, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&pv))); winapi.Failed(hr) {
		return winapi.HRError("设置回声消除属性", hr)
	}
	return nil
}

// aecMediaBuffer is a minimal COM IMediaBuffer allocated on the unmanaged COM
// heap (CoTaskMemAlloc) so native Voice Capture DSP never writes into Go heap
// memory and Go GC never moves or collects it.
type aecMediaBuffer struct {
	vtable  *[6]uintptr
	refs    int32
	length  uint32
	maxLen  uint32
	_       uint32
	dataPtr unsafe.Pointer
}

var (
	aecBufVtable = [6]uintptr{
		syscall.NewCallback(aecBufQI),
		syscall.NewCallback(aecBufAddRef),
		syscall.NewCallback(aecBufRelease),
		syscall.NewCallback(aecBufSetLength),
		syscall.NewCallback(aecBufGetMaxLength),
		syscall.NewCallback(aecBufGetBufferAndLength),
	}
	// Maps unmanaged COM object addresses back to their typed pointers without
	// converting arbitrary uintptr values to unsafe.Pointer inside callbacks.
	aecBuffers sync.Map // map[uintptr]*aecMediaBuffer
)

func lookupAECBuf(this uintptr) *aecMediaBuffer {
	v, ok := aecBuffers.Load(this)
	if !ok {
		return nil
	}
	return v.(*aecMediaBuffer)
}

func allocAECBuffer(capacity uint32) (*aecMediaBuffer, error) {
	hdrSize := unsafe.Sizeof(aecMediaBuffer{})
	vtableSize := unsafe.Sizeof(aecBufVtable)
	raw := winapi.AllocMem(hdrSize + vtableSize + uintptr(capacity))
	if raw == nil {
		return nil, errors.New("分配回声消除缓冲区失败")
	}
	vt := (*[6]uintptr)(unsafe.Add(raw, hdrSize))
	*vt = aecBufVtable
	buf := (*aecMediaBuffer)(raw)
	*buf = aecMediaBuffer{
		vtable:  vt,
		refs:    1,
		maxLen:  capacity,
		dataPtr: unsafe.Add(raw, hdrSize+vtableSize),
	}
	aecBuffers.Store(uintptr(raw), buf)
	return buf, nil
}

func aecBufQI(this, riid, ppv uintptr) uintptr {
	if ppv == 0 {
		return 0x80004003 // E_POINTER
	}
	out := (*uintptr)(*(*unsafe.Pointer)(unsafe.Pointer(&ppv)))
	if lookupAECBuf(this) == nil || riid == 0 {
		*out = 0
		return 0x80004002 // E_NOINTERFACE
	}
	guid := *(*windows.GUID)(*(*unsafe.Pointer)(unsafe.Pointer(&riid)))
	iidUnknown := windows.GUID{Data4: [8]byte{0xc0, 0, 0, 0, 0, 0, 0, 0x46}}
	if guid == iidUnknown || guid == iidMediaBuffer {
		*out = this
		aecBufAddRef(this)
		return 0
	}
	*out = 0
	return 0x80004002 // E_NOINTERFACE
}

func aecBufAddRef(this uintptr) uintptr {
	b := lookupAECBuf(this)
	if b == nil {
		return 0
	}
	return uintptr(atomic.AddInt32(&b.refs, 1))
}

func aecBufRelease(this uintptr) uintptr {
	b := lookupAECBuf(this)
	if b == nil {
		return 0
	}
	r := atomic.AddInt32(&b.refs, -1)
	if r <= 0 {
		aecBuffers.Delete(this)
		winapi.FreeMem(this)
		return 0
	}
	return uintptr(r)
}

func aecBufSetLength(this, cb uintptr) uintptr {
	b := lookupAECBuf(this)
	if b == nil || uint32(cb) > b.maxLen {
		return 0x80070057 // E_INVALIDARG
	}
	b.length = uint32(cb)
	return 0
}

func aecBufGetMaxLength(this, pcb uintptr) uintptr {
	if pcb == 0 {
		return 0x80004003
	}
	b := lookupAECBuf(this)
	if b == nil {
		return 0x80004003
	}
	*(*uint32)(*(*unsafe.Pointer)(unsafe.Pointer(&pcb))) = b.maxLen
	return 0
}

func aecBufGetBufferAndLength(this, ppBuf, pcb uintptr) uintptr {
	b := lookupAECBuf(this)
	if b == nil {
		return 0x80004003
	}
	if ppBuf != 0 {
		*(*unsafe.Pointer)(*(*unsafe.Pointer)(unsafe.Pointer(&ppBuf))) = b.dataPtr
	}
	if pcb != 0 {
		*(*uint32)(*(*unsafe.Pointer)(unsafe.Pointer(&pcb))) = b.length
	}
	return 0
}

// findEndpointIndex returns the active endpoint index for flow (eCapture or
// eRender) matching deviceID, or the system default eConsole endpoint when
// deviceID is empty.
func findEndpointIndex(e *winapi.Object, flow uintptr, deviceID string) int32 {
	if deviceID == "" {
		var def *winapi.Object
		if winapi.Failed(e.Call(enumDefault, flow, eConsole, uintptr(unsafe.Pointer(&def)))) || def == nil {
			return -1
		}
		deviceID, _ = deviceInfo(def)
		def.Release()
	}
	var coll *winapi.Object
	if winapi.Failed(e.Call(enumEndpoints, flow, deviceActive, uintptr(unsafe.Pointer(&coll)))) || coll == nil {
		return -1
	}
	defer coll.Release()
	var count uint32
	coll.Call(collCount, uintptr(unsafe.Pointer(&count)))
	for i := uint32(0); i < count; i++ {
		var d *winapi.Object
		if winapi.Failed(coll.Call(collItem, uintptr(i), uintptr(unsafe.Pointer(&d)))) || d == nil {
			continue
		}
		id, _ := deviceInfo(d)
		d.Release()
		if id == deviceID {
			return int32(i)
		}
	}
	return -1
}

// keepRenderActive opens a silent shared-mode render stream on the default
// speaker endpoint so the WASAPI loopback reference clock used internally by
// Voice Capture DSP stays active even when no other app is playing audio.
func keepRenderActive(e *winapi.Object) func() {
	var dev *winapi.Object
	if winapi.Failed(e.Call(enumDefault, eRender, eConsole, uintptr(unsafe.Pointer(&dev)))) || dev == nil {
		return func() {}
	}
	var client *winapi.Object
	if winapi.Failed(dev.Call(devActivate, uintptr(unsafe.Pointer(&iidAudioClient)), 0x17, 0, uintptr(unsafe.Pointer(&client)))) || client == nil {
		dev.Release()
		return func() {}
	}
	var mixFmt uintptr
	if winapi.Failed(client.Call(clientGetMixFormat, uintptr(unsafe.Pointer(&mixFmt)))) || mixFmt == 0 {
		client.Release()
		dev.Release()
		return func() {}
	}
	hr := client.Call(clientInit, 0, 0, 1_000_000, 0, mixFmt, 0)
	winapi.FreeMem(mixFmt)
	if winapi.Failed(hr) || winapi.Failed(client.Call(clientStart)) {
		client.Release()
		dev.Release()
		return func() {}
	}
	return func() {
		client.Call(clientStop)
		client.Release()
		dev.Release()
	}
}

// recordAEC captures 16 kHz mono 16-bit PCM through Windows Voice Capture DSP
// with Acoustic Echo Cancellation enabled. Returns an error before calling
// ready() if AEC cannot be initialized so the caller can fall back to plain WASAPI.
func recordAEC(ctx context.Context, e *winapi.Object, deviceID string, chunks chan<- []byte, ready func()) error {
	stopSilent := keepRenderActive(e)
	defer stopSilent()

	buf, err := allocAECBuffer(16000 * 2 / 5)
	if err != nil {
		return err
	}
	defer aecBufRelease(uintptr(unsafe.Pointer(buf)))

	dmo, err := winapi.Create(&clsidWMAudioAEC, &iidMediaObject)
	if err != nil {
		return err
	}
	defer dmo.Release()

	var store *winapi.Object
	if hr := dmo.Call(0, uintptr(unsafe.Pointer(&iidPropStore)), uintptr(unsafe.Pointer(&store))); winapi.Failed(hr) || store == nil {
		return winapi.HRError("获取回声消除属性接口", hr)
	}
	defer store.Release()

	// SINGLE_CHANNEL_AEC (0) + DMO source mode (true).
	if err := setPropI4(store, 2, 3, 0); err != nil { // MFPKEY_WMAAECMA_SYSTEM_MODE (PID_FIRST_USABLE+0)
		return err
	}
	if err := setPropI4(store, 3, 11, -1); err != nil { // MFPKEY_WMAAECMA_DMO_SOURCE_MODE (VT_BOOL, VARIANT_TRUE)
		return err
	}
	// Bind explicitly to the selected mic and the default eConsole render device;
	// otherwise Voice Capture DSP defaults to the eCommunications speaker, which
	// can differ from the active playback speaker.
	micIdx := findEndpointIndex(e, eCapture, deviceID)
	spkIdx := findEndpointIndex(e, eRender, "")
	if micIdx >= 0 || spkIdx >= 0 {
		packed := int32((uint32(spkIdx&0xffff) << 16) | uint32(micIdx&0xffff))
		_ = setPropI4(store, 4, 3, packed) // MFPKEY_WMAAECMA_DEVICE_INDEXES
	}
	// ASR-friendly feature tuning: keep linear AEC with 256 ms tail and light
	// residual suppression, but disable telephony features that clip words or
	// distort speech (NS, AGC, VAD, center clipping, comfort noise fill).
	if setPropI4(store, 5, 11, -1) == nil { // MFPKEY_WMAAECMA_FEATURE_MODE = TRUE
		_ = setPropI4(store, 7, 3, 256) // MFPKEY_WMAAECMA_FEATR_ECHO_LENGTH = 256 ms
		_ = setPropI4(store, 8, 3, 0)   // MFPKEY_WMAAECMA_FEATR_NS = off
		_ = setPropI4(store, 9, 11, 0)  // MFPKEY_WMAAECMA_FEATR_AGC = off
		_ = setPropI4(store, 10, 3, 1)  // MFPKEY_WMAAECMA_FEATR_AES = 1 pass (gentle)
		_ = setPropI4(store, 11, 3, 0)  // MFPKEY_WMAAECMA_FEATR_VAD = off
		_ = setPropI4(store, 12, 11, 0) // MFPKEY_WMAAECMA_FEATR_CENTER_CLIP = off
		_ = setPropI4(store, 13, 11, 0) // MFPKEY_WMAAECMA_FEATR_NOISE_FILL = off
	}

	format := waveFormat{Tag: 1, Channels: 1, SamplesPerSec: 16000, BytesPerSec: 32000, BlockAlign: 2, Bits: 16}
	mt := dmoMediaType{
		MajorType:        mediaTypeAudio,
		Subtype:          mediaSubtypePCM,
		FixedSizeSamples: 1,
		SampleSize:       2,
		FormatType:       formatWaveFormatEx,
		FormatSize:       uint32(unsafe.Sizeof(format)),
		Format:           unsafe.Pointer(&format),
	}
	if hr := dmo.Call(dmoSetOutputType, 0, uintptr(unsafe.Pointer(&mt)), 0); winapi.Failed(hr) {
		return winapi.HRError("设置回声消除输出格式", hr)
	}
	if hr := dmo.Call(dmoAllocResources); winapi.Failed(hr) {
		return winapi.HRError("分配回声消除资源", hr)
	}
	defer dmo.Call(dmoFreeResources)

	ready()
	const chunkSize = 1280 // 40 ms
	pending := make([]byte, 0, chunkSize*2)
	ticker := time.NewTicker(40 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
		for {
			buf.length = 0
			out := dmoOutputBuffer{Buffer: unsafe.Pointer(buf)}
			var status uint32
			hr := dmo.Call(dmoProcessOutput, 0, 1, uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&status)))
			if winapi.Failed(hr) {
				return errors.New("回声消除采集中断")
			}
			if buf.length > 0 {
				pending = append(pending, unsafe.Slice((*byte)(buf.dataPtr), buf.length)...)
			}
			if out.Status&dmoOutputDataPending == 0 {
				break
			}
		}
		for len(pending) >= chunkSize {
			select {
			case chunks <- append([]byte(nil), pending[:chunkSize]...):
			default:
				return fmt.Errorf("音频发送积压，已停止以避免丢失语音")
			}
			pending = append(pending[:0], pending[chunkSize:]...)
		}
	}
}
