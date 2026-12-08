package ui

import (
	"encoding/binary"
	"math"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/KotoType/KotoType/internal/config"
)

var playSound = windows.NewLazySystemDLL("winmm.dll").NewProc("PlaySoundW")

const (
	sndSync      = 0x0
	sndAsync     = 0x1
	sndMemory    = 0x4
	sndLoop      = 0x8
	sndNoDefault = 0x10
)

func wrapWAV(rate uint32, pcm []byte) []byte {
	wav := make([]byte, 0, 44+len(pcm))
	wav = append(wav, "RIFF"...)
	wav = binary.LittleEndian.AppendUint32(wav, uint32(36+len(pcm)))
	wav = append(wav, "WAVEfmt "...)
	wav = binary.LittleEndian.AppendUint32(wav, 16)
	wav = binary.LittleEndian.AppendUint16(wav, 1) // PCM
	wav = binary.LittleEndian.AppendUint16(wav, 1) // mono
	wav = binary.LittleEndian.AppendUint32(wav, rate)
	wav = binary.LittleEndian.AppendUint32(wav, rate*2)
	wav = binary.LittleEndian.AppendUint16(wav, 2)
	wav = binary.LittleEndian.AppendUint16(wav, 16)
	wav = append(wav, "data"...)
	wav = binary.LittleEndian.AppendUint32(wav, uint32(len(pcm)))
	return append(wav, pcm...)
}

// chime synthesizes a short two-note WAV in memory: rising for start,
// falling for stop. Kept alive in globals because playback is asynchronous.
func chime(notes ...float64) []byte {
	const rate, noteLen = 44100, 0.09
	samples := int(rate * noteLen)
	pcm := make([]byte, 0, len(notes)*samples*2)
	for _, freq := range notes {
		for i := range samples {
			t := float64(i) / rate
			// Quick attack, exponential decay: a soft "ding".
			envelope := math.Min(1, t*200) * math.Exp(-t*28)
			v := 0.35 * envelope * (math.Sin(2*math.Pi*freq*t) + 0.3*math.Sin(4*math.Pi*freq*t))
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v*32767)))
		}
	}
	return wrapWAV(rate, pcm)
}

func clampSample(v float64) int16 {
	if v > 1 {
		v = 1
	} else if v < -1 {
		v = -1
	}
	return int16(v * 32767)
}

// synthListeningWav builds a seamless looping WAV for the given mode,
// volume scale (0.01..1.0), and interval/breath period in seconds (0.2..10).
func synthListeningWav(mode string, volScale, intervalSec float64) []byte {
	const rate = 44100
	samples := max(1, int(math.Round(rate*intervalSec)))
	pcm := make([]byte, 0, samples*2)

	switch mode {
	case "pulse":
		gain := 0.34 * volScale
		dur := min(0.16, intervalSec*0.75)
		for i := range samples {
			t := float64(i) / rate
			var v float64
			if t < dur {
				attack := 1.0
				if t < 0.035 {
					attack = 0.5 - 0.5*math.Cos(math.Pi*t/0.035)
				}
				env := attack * math.Exp(-t*22)
				v = gain * env * (math.Sin(2*math.Pi*392*t) + 0.18*math.Sin(2*math.Pi*784*t))
			}
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(clampSample(v)))
		}
	case "tick":
		gain := 0.38 * volScale
		dur := min(0.055, intervalSec*0.5)
		for i := range samples {
			t := float64(i) / rate
			var v float64
			if t < dur {
				attack := math.Min(1, t/0.004)
				env := attack * math.Exp(-t*75)
				v = gain * env * math.Sin(2*math.Pi*260*t)
			}
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(clampSample(v)))
		}
	case "ambient":
		gain := 0.15 * volScale
		// Round carrier cycle counts to integers so the loop boundary is click-free.
		dur := float64(samples) / rate
		c1 := math.Max(1, math.Round(196*dur))
		c2 := math.Max(1, math.Round(294*dur))
		for i := range samples {
			frac := float64(i) / float64(samples)
			breath := 0.55 + 0.45*(0.5-0.5*math.Cos(2*math.Pi*frac))
			v := gain * breath * (0.7*math.Sin(2*math.Pi*c1*frac) + 0.3*math.Sin(2*math.Pi*c2*frac))
			pcm = binary.LittleEndian.AppendUint16(pcm, uint16(clampSample(v)))
		}
	default:
		return nil
	}
	return wrapWAV(rate, pcm)
}

var (
	startSound = chime(880, 1318.5) // A5 -> E6
	stopSound  = chime(1318.5, 880)

	soundMu       sync.Mutex
	soundGen      uint64
	soundLooping  bool
	activeLoopWav []byte // Keeps the memory buffer alive while PlaySoundW loops asynchronously.
)

func listeningWav(c config.Config) []byte {
	return synthListeningWav(c.ListeningSound, c.ListeningVolumeScale(), c.ListeningIntervalSec())
}

func play(wav []byte) {
	soundMu.Lock()
	soundGen++
	soundLooping = false
	soundMu.Unlock()
	playSound.Call(uintptr(unsafe.Pointer(&wav[0])), 0, sndMemory|sndAsync|sndNoDefault)
}

// startListeningSound loops the configured listening cue; when delay is true,
// it waits briefly so the opening chime finishes cleanly first.
func startListeningSound(c config.Config, delay bool) {
	wav := listeningWav(c)
	if wav == nil {
		stopListeningSound()
		return
	}
	soundMu.Lock()
	soundGen++
	gen := soundGen
	soundMu.Unlock()

	begin := func() {
		soundMu.Lock()
		if soundGen != gen {
			soundMu.Unlock()
			return
		}
		soundLooping = true
		activeLoopWav = wav
		soundMu.Unlock()
		playSound.Call(uintptr(unsafe.Pointer(&wav[0])), 0, sndMemory|sndAsync|sndLoop|sndNoDefault)
	}
	if delay {
		time.AfterFunc(260*time.Millisecond, begin)
		return
	}
	begin()
}

// stopListeningSound silences any active or pending listening cue without
// interrupting one-shot chimes.
func stopListeningSound() {
	soundMu.Lock()
	soundGen++
	wasLooping := soundLooping
	soundLooping = false
	soundMu.Unlock()
	if wasLooping {
		playSound.Call(0, 0, sndSync)
	}
}

// previewListeningSound plays c's listening cue briefly so the user can audition
// volume and interval changes immediately in settings.
func previewListeningSound(c config.Config) {
	wav := listeningWav(c)
	if wav == nil {
		stopListeningSound()
		return
	}
	soundMu.Lock()
	soundGen++
	gen := soundGen
	soundLooping = true
	activeLoopWav = wav
	soundMu.Unlock()
	playSound.Call(uintptr(unsafe.Pointer(&wav[0])), 0, sndMemory|sndAsync|sndLoop|sndNoDefault)
	dur := max(2200*time.Millisecond, time.Duration(c.ListeningIntervalSec()*2.1*float64(time.Second)))
	dur = min(dur, 4500*time.Millisecond)
	time.AfterFunc(dur, func() {
		soundMu.Lock()
		if soundGen != gen {
			soundMu.Unlock()
			return
		}
		soundLooping = false
		soundMu.Unlock()
		playSound.Call(0, 0, sndSync)
	})
}
