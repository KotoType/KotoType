package audio

import (
	"math"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/winapi"
)

// Audio ducking: temporarily lowers the default render endpoint's master volume
// while dictating and restores it when dictation ends.

var iidEndpointVolume = windows.GUID{Data1: 0x5cdf2c82, Data2: 0x841e, Data3: 0x4546, Data4: [8]byte{0x97, 0x22, 0x0c, 0xf7, 0x40, 0x78, 0x22, 0x9a}}

const (
	eRender            = 0
	volSetMasterScalar = 7  // IAudioEndpointVolume::SetMasterVolumeLevelScalar
	volGetMasterScalar = 9  // IAudioEndpointVolume::GetMasterVolumeLevelScalar
	volGetMute         = 15 // IAudioEndpointVolume::GetMute
	duckFactor         = 0.25
	duckMaxLevel       = 0.15
)

func withMasterVolume(f func(v *winapi.Object)) {
	_ = withEnumerator(func(e *winapi.Object) error {
		var dev *winapi.Object
		if winapi.Failed(e.Call(enumDefault, eRender, eConsole, uintptr(unsafe.Pointer(&dev)))) || dev == nil {
			return nil
		}
		defer dev.Release()
		var vol *winapi.Object
		if winapi.Failed(dev.Call(devActivate, uintptr(unsafe.Pointer(&iidEndpointVolume)), 1|4, 0, uintptr(unsafe.Pointer(&vol)))) || vol == nil {
			return nil
		}
		defer vol.Release()
		f(vol)
		return nil
	})
}

// Duck lowers the system master volume for the duration of a dictation and
// returns a restore function that reverts it (unless the user manually changed
// the volume in the meantime).
func Duck() func() {
	var orig, ducked float32
	var changed bool
	withMasterVolume(func(vol *winapi.Object) {
		var muted int32
		if winapi.Failed(vol.Call(volGetMute, uintptr(unsafe.Pointer(&muted)))) || muted != 0 {
			return
		}
		if winapi.Failed(vol.Call(volGetMasterScalar, uintptr(unsafe.Pointer(&orig)))) {
			return
		}
		target := min(orig*duckFactor, duckMaxLevel)
		if target >= orig-0.02 {
			return // Already quiet enough.
		}
		if !winapi.Failed(vol.Call(volSetMasterScalar, uintptr(math.Float32bits(target)), 0)) {
			ducked = target
			changed = true
		}
	})
	if !changed {
		return func() {}
	}
	return func() {
		withMasterVolume(func(vol *winapi.Object) {
			var cur float32
			if winapi.Failed(vol.Call(volGetMasterScalar, uintptr(unsafe.Pointer(&cur)))) {
				return
			}
			// Only restore if the user did not manually adjust volume while dictating.
			if math.Abs(float64(cur-ducked)) < 0.03 {
				vol.Call(volSetMasterScalar, uintptr(math.Float32bits(orig)), 0)
			}
		})
	}
}
