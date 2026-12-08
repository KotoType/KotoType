package ui

import (
	"encoding/binary"
	"math"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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

// pulseLoop synthesizes a 1-second seamless loop with one very soft, warm
// sine swell (~392 Hz, G4) per second. Gentle attack/release avoids startling
// clicks and stays well below speech level.
func pulseLoop() []byte {
	const rate = 44100
	pcm := make([]byte, 0, rate*2)
	for i := range rate {
		t := float64(i) / rate
		var v float64
		if t < 0.16 {
			// Smooth raised-cosine fade-in (35 ms) + exponential warm tail.
			attack := 1.0
			if t < 0.035 {
				attack = 0.5 - 0.5*math.Cos(math.Pi*t/0.035)
			}
			env := attack * math.Exp(-t*22)
			v = 0.085 * env * (math.Sin(2*math.Pi*392*t) + 0.18*math.Sin(2*math.Pi*784*t))
		}
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v*32767)))
	}
	return wrapWAV(rate, pcm)
}

// tickLoop synthesizes a 1-second seamless loop with one subtle muted woody
// tap (~260 Hz) per second.
func tickLoop() []byte {
	const rate = 44100
	pcm := make([]byte, 0, rate*2)
	for i := range rate {
		t := float64(i) / rate
		var v float64
		if t < 0.055 {
			attack := math.Min(1, t/0.004)
			env := attack * math.Exp(-t*75)
			v = 0.095 * env * math.Sin(2*math.Pi*260*t)
		}
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v*32767)))
	}
	return wrapWAV(rate, pcm)
}

// ambientLoop synthesizes a 1-second seamless low-volume warm breathing bed
// (196 Hz + 294 Hz, exact integer cycle counts so loop boundaries are click-free).
func ambientLoop() []byte {
	const rate = 44100
	pcm := make([]byte, 0, rate*2)
	for i := range rate {
		t := float64(i) / rate
		breath := 0.55 + 0.45*(0.5-0.5*math.Cos(2*math.Pi*t))
		v := 0.038 * breath * (0.7*math.Sin(2*math.Pi*196*t) + 0.3*math.Sin(2*math.Pi*294*t))
		pcm = binary.LittleEndian.AppendUint16(pcm, uint16(int16(v*32767)))
	}
	return wrapWAV(rate, pcm)
}

var (
	startSound = chime(880, 1318.5) // A5 -> E6
	stopSound  = chime(1318.5, 880)
	pulseWav   = pulseLoop()
	tickWav    = tickLoop()
	ambientWav = ambientLoop()

	soundMu      sync.Mutex
	soundGen     uint64
	soundLooping bool
)

func listeningWav(mode string) []byte {
	switch mode {
	case "pulse":
		return pulseWav
	case "tick":
		return tickWav
	case "ambient":
		return ambientWav
	default:
		return nil
	}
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
func startListeningSound(mode string, delay bool) {
	wav := listeningWav(mode)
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

// previewListeningSound plays mode briefly so the user can audition it in settings.
func previewListeningSound(mode string) {
	wav := listeningWav(mode)
	if wav == nil {
		stopListeningSound()
		return
	}
	soundMu.Lock()
	soundGen++
	gen := soundGen
	soundLooping = true
	soundMu.Unlock()
	playSound.Call(uintptr(unsafe.Pointer(&wav[0])), 0, sndMemory|sndAsync|sndLoop|sndNoDefault)
	time.AfterFunc(2200*time.Millisecond, func() {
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
