package main

import (
	"fmt"
	"math"
	"sync"
	"time"
)

// Voice chat engine.
//
// Microphone: either Steam's (ISteamUser voice API: the device chosen in
// Steam's settings, Steam's own codec and noise handling), or a Windows
// input device the user picks (waveIn + our ADPCM codec + our voice gate),
// because the Steam API cannot record from a chosen device.
//
// Every voice payload starts with a codec byte (codecSteam / codecADPCM);
// receivers decode both and mix everyone into the chosen output device.
//
// Test mode runs the same engine without a room: the meter moves and you
// hear yourself, exactly as the others would.

const (
	mixRate        = 24000
	frameSamples   = mixRate / 50          // 20 ms
	voiceTick      = 20 * time.Millisecond // GetVoice "once per frame"
	playBuffers    = 5                     // x 20 ms queued at the device
	recBuffers     = 6
	prebufferMs    = 80  // jitter buffer before a speaker starts
	maxBufferMs    = 500 // hard limit (oldest audio dropped)
	catchUpMs      = 200 // above this, play 2% faster to bring latency down
	fadeSamples    = 120 // 5 ms ramps at start / when a speaker runs dry (no clicks)
	speakingWindow = 300 * time.Millisecond
	gateHangover   = 300 * time.Millisecond // keep sending briefly after speech

	codecSteam = 0
	codecADPCM = 1 // v1.1.0 (still decoded)
	codecULaw  = 2 // G.711 mu-law: 8 bits a sample, no state between packets

	micSteamKey = "steam" // voiceConfig.InDev for Steam's own microphone
)

type pttKey struct {
	Label string
	VK    int
}

// push-to-talk keys offered in the settings (mouse side buttons are popular)
var pttKeys = []pttKey{
	{"Fare yan tuşu (geri)", 0x05},
	{"Fare yan tuşu (ileri)", 0x06},
	{"Caps Lock", 0x14},
	{"V", 0x56},
	{"B", 0x42},
	{"T", 0x54},
	{"Sol Alt", 0xA4},
	{"Sol Ctrl", 0xA2},
	{"Sol Shift", 0xA0},
}

// voiceConfig is what the settings choose.
type voiceConfig struct {
	InDev   string  // "" = Windows default microphone, micSteamKey = Steam's
	OutDev  string  // "" = Windows default
	MicGain float32 // 1 = unchanged
	OutGain float32
	Gate    float64 // dBFS a Windows-device mic must reach to send
}

func defaultVoiceConfig() voiceConfig {
	return voiceConfig{MicGain: 1, OutGain: 1, Gate: -45}
}

type voicePkt struct {
	from uint64
	data []byte // codec byte + payload
}

type speaker struct {
	pcm       []int16
	started   bool
	fade      float32 // 0..1, ramps up when a speaker starts
	lastAudio time.Time
}

var vc = struct {
	sync.Mutex
	on, test  bool
	muted     bool
	deaf      bool
	ptt       bool
	pttVK     int
	cfg       voiceConfig
	speakers  map[uint64]*speaker
	volume    map[uint64]float32
	selfSpeak time.Time
	level     float64 // last mic frame, dBFS (after gain)
	gateOpen  bool
	problem   string
	stop      chan struct{}
	done      sync.WaitGroup
}{
	pttVK:  0x05,
	cfg:    defaultVoiceConfig(),
	volume: map[uint64]float32{},
	level:  -100,
}

var voiceInbox = make(chan voicePkt, 512)

// voiceIncoming queues a received packet (called with mu held; never blocks).
func voiceIncoming(from uint64, data []byte) {
	if from == selfID || len(data) < 2 {
		return
	}
	select {
	case voiceInbox <- voicePkt{from, data}:
	default: // player is behind: dropping is better than delaying
	}
}

func voiceActive() bool {
	vc.Lock()
	defer vc.Unlock()
	return vc.on && !vc.test
}

func voiceTesting() bool {
	vc.Lock()
	defer vc.Unlock()
	return vc.on && vc.test
}

func voiceSetConfig(c voiceConfig) {
	vc.Lock()
	vc.cfg = c
	vc.Unlock()
}

func voiceConfigNow() voiceConfig {
	vc.Lock()
	defer vc.Unlock()
	return vc.cfg
}

// voiceStart joins voice chat in the current room (stops a running test).
func voiceStart() error {
	voiceTestStop()
	if err := engineStart(false); err != nil {
		return err
	}
	vc.Lock()
	muted := vc.muted
	vc.Unlock()
	setMyVoiceState(true, muted)
	logf("Sese baglandin")
	return nil
}

// voiceTestStart plays my own microphone back to me (not while in voice).
func voiceTestStart() error {
	if voiceActive() {
		return fmt.Errorf("sesli sohbetteyken test edilemez; seviye göstergesi zaten canlı")
	}
	return engineStart(true)
}

func voiceTestStop() {
	if voiceTesting() {
		engineStop()
	}
}

// voiceStop leaves voice chat. publish=false when the room is already gone.
func voiceStop(publish bool) {
	if !voiceActive() {
		return
	}
	engineStop()
	if publish {
		setMyVoiceState(false, false)
	}
	logf("Sesten ayrildin")
}

// voiceRestart re-opens the devices after a settings change.
func voiceRestart() error {
	vc.Lock()
	on, test := vc.on, vc.test
	vc.Unlock()
	if !on {
		return nil
	}
	engineStop()
	return engineStart(test)
}

func engineStart(test bool) error {
	vc.Lock()
	defer vc.Unlock()
	if vc.on {
		return nil
	}
	cfg := vc.cfg
	out, err := openWaveOut(deviceID(outputDevices(), cfg.OutDev), mixRate, playBuffers, frameSamples)
	if err != nil {
		return err
	}
	var in *waveIn
	if cfg.InDev != micSteamKey {
		if in, err = openWaveIn(deviceID(inputDevices(), cfg.InDev), mixRate, recBuffers, frameSamples); err != nil {
			out.close()
			return err
		}
	}
	for len(voiceInbox) > 0 { // stale packets from an earlier session
		<-voiceInbox
	}
	vc.on, vc.test, vc.problem = true, test, ""
	vc.level, vc.gateOpen = -100, false
	vc.speakers = map[uint64]*speaker{}
	vc.stop = make(chan struct{})
	vc.done.Add(2)
	if in != nil {
		go deviceCaptureLoop(vc.stop, in, test)
	} else {
		go steamCaptureLoop(vc.stop, test)
	}
	go playLoop(vc.stop, out)
	return nil
}

func engineStop() {
	vc.Lock()
	if !vc.on {
		vc.Unlock()
		return
	}
	vc.on = false
	close(vc.stop)
	vc.Unlock()
	vc.done.Wait()
	vc.Lock()
	vc.level, vc.gateOpen = -100, false
	vc.Unlock()
}

func voiceSetMuted(m bool) {
	vc.Lock()
	vc.muted = m
	on := vc.on && !vc.test
	vc.Unlock()
	if on {
		setMyVoiceState(true, m)
	}
}

func voiceSetDeaf(d bool) {
	vc.Lock()
	vc.deaf = d
	vc.Unlock()
}

func voiceSetPTT(on bool, vk int) {
	vc.Lock()
	vc.ptt, vc.pttVK = on, vk
	vc.Unlock()
}

func voiceSetVolume(id uint64, v float32) {
	vc.Lock()
	vc.volume[id] = v
	vc.Unlock()
}

func voiceVolume(id uint64) float32 {
	vc.Lock()
	defer vc.Unlock()
	if v, ok := vc.volume[id]; ok {
		return v
	}
	return 1
}

func voiceVolumes() map[uint64]float32 {
	vc.Lock()
	defer vc.Unlock()
	out := map[uint64]float32{}
	for k, v := range vc.volume {
		out[k] = v
	}
	return out
}

// voiceProblem returns a user-facing problem (e.g. restricted account), if any.
func voiceProblem() string {
	vc.Lock()
	defer vc.Unlock()
	return vc.problem
}

// micLevel: last frame level in dBFS and whether it is being sent.
func micLevel() (float64, bool) {
	vc.Lock()
	defer vc.Unlock()
	return vc.level, vc.gateOpen
}

// speakingNow returns who was heard in the last few hundred ms (me included).
func speakingNow() map[uint64]bool {
	vc.Lock()
	defer vc.Unlock()
	out := map[uint64]bool{}
	if !vc.on {
		return out
	}
	now := time.Now()
	if now.Sub(vc.selfSpeak) < speakingWindow {
		out[selfID] = true
	}
	for id, s := range vc.speakers {
		if id != selfID && now.Sub(s.lastAudio) < speakingWindow {
			out[id] = true
		}
	}
	return out
}

// talkAllowed: not muted, and the push-to-talk key held if that mode is on.
func talkAllowed() bool {
	vc.Lock()
	muted, ptt, vk := vc.muted, vc.ptt, vc.pttVK
	vc.Unlock()
	return !muted && (!ptt || keyDown(vk))
}

func pttMode() bool {
	vc.Lock()
	defer vc.Unlock()
	return vc.ptt
}

// levelDB is the RMS level of a frame in dBFS (-100 for silence).
func levelDB(pcm []int16) float64 {
	if len(pcm) == 0 {
		return -100
	}
	var sum float64
	for _, v := range pcm {
		f := float64(v) / 32768
		sum += f * f
	}
	rms := math.Sqrt(sum / float64(len(pcm)))
	if rms < 1e-5 {
		return -100
	}
	return 20 * math.Log10(rms)
}

func applyGain(pcm []int16, g float32) {
	if g == 1 {
		return
	}
	for i, v := range pcm {
		pcm[i] = int16(clamp16(int(float32(v) * g)))
	}
}

// emit sends (or, in test mode, plays back to me) one captured payload.
func emit(test bool, payload []byte, pcm []int16) {
	vc.Lock()
	vc.selfSpeak = time.Now()
	vc.Unlock()
	if test {
		addSpeakerPCM(selfID, pcm)
		return
	}
	sendMyVoice(payload)
}

// steamCaptureLoop records through Steam (its configured microphone).
func steamCaptureLoop(stop chan struct{}, test bool) {
	defer vc.done.Done()
	buf := make([]byte, 16<<10) // docs: 8 KiB or more
	dec := make([]byte, 20<<10)
	recording, draining := false, false
	t := time.NewTicker(voiceTick)
	defer t.Stop()
	defer func() {
		if recording {
			stopVoiceRecording()
		}
	}()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
		}
		want := talkAllowed()
		if want && !recording {
			startVoiceRecording()
			recording, draining = true, false
		} else if !want && recording {
			// Steam keeps recording a moment after this (people release
			// push-to-talk early); read until it says NotRecording.
			stopVoiceRecording()
			recording, draining = false, true
		}
		if !recording && !draining {
			vc.Lock()
			vc.level, vc.gateOpen = -100, false
			vc.Unlock()
			continue
		}
		r, n := availableVoice()
		switch {
		case r == voiceOK && n > 0:
			r2, data := getVoice(buf)
			if r2 != voiceOK || len(data) == 0 {
				continue
			}
			// decode my own packet for the meter (and the test playback)
			var pcm []int16
			if r3, w := decompressVoice(data, dec, mixRate); r3 == voiceOK {
				pcm = bytesToPCM(dec[:w])
			}
			vc.Lock()
			g := vc.cfg.MicGain
			vc.Unlock()
			applyGain(pcm, g)
			vc.Lock()
			vc.level, vc.gateOpen = levelDB(pcm), true
			vc.Unlock()
			payload := append([]byte{codecSteam}, data...)
			emit(test, payload, pcm)
		case r == voiceNoData:
			vc.Lock()
			vc.level, vc.gateOpen = -100, false // Steam sends nothing while you are silent
			vc.Unlock()
		case r == voiceNotRecording:
			draining = false
		case r == voiceRestricted:
			vc.Lock()
			vc.problem = "Steam bu hesapta mikrofon kullanımını kısıtlıyor. Ayarlar > Ses'ten bir Windows mikrofonu seç."
			vc.Unlock()
		}
	}
}

// deviceCaptureLoop records from a chosen Windows microphone, gates it by
// level (or push-to-talk) and encodes it with ADPCM.
func deviceCaptureLoop(stop chan struct{}, in *waveIn, test bool) {
	defer vc.done.Done()
	defer in.close()
	var lastLoud time.Time
	var pending []int16
	for {
		select {
		case <-stop:
			return
		default:
		}
		in.read(func(pcm []int16) { pending = append(pending, pcm...) })
		for len(pending) >= frameSamples {
			frame := pending[:frameSamples:frameSamples]
			pending = pending[frameSamples:]
			vc.Lock()
			cfg := vc.cfg
			vc.Unlock()
			applyGain(frame, cfg.MicGain)
			lvl := levelDB(frame)
			now := time.Now()
			open := false
			if talkAllowed() {
				if pttMode() {
					open = true
				} else {
					if lvl >= cfg.Gate {
						lastLoud = now
					}
					open = now.Sub(lastLoud) < gateHangover
				}
			}
			vc.Lock()
			vc.level, vc.gateOpen = lvl, open
			vc.Unlock()
			if !open {
				continue
			}
			payload := make([]byte, 1+len(frame))
			payload[0] = codecULaw
			for i, v := range frame {
				payload[1+i] = ulawEncode(v)
			}
			emit(test, payload, frame)
		}
		pending = append([]int16(nil), pending...) // don't pin old buffers
		time.Sleep(5 * time.Millisecond)
	}
}

func playLoop(stop chan struct{}, out *waveOut) {
	defer vc.done.Done()
	defer out.close()
	dec := make([]byte, 20<<10) // docs: start around 20 KiB, grow on BufferTooSmall
	for {
		select {
		case <-stop:
			return
		default:
		}
	drain:
		for {
			select {
			case p := <-voiceInbox:
				dec = decodeInto(p, dec)
			default:
				break drain
			}
		}
		vc.Lock()
		out.refill(func(frame []int16) { mixFrame(frame, vc.speakers, vc.volume, vc.deaf, vc.cfg.OutGain) })
		vc.Unlock()
		time.Sleep(4 * time.Millisecond)
	}
}

func bytesToPCM(b []byte) []int16 {
	out := make([]int16, len(b)/2)
	for i := range out {
		out[i] = int16(uint16(b[2*i]) | uint16(b[2*i+1])<<8)
	}
	return out
}

// decodeInto decodes one packet (either codec) into the speaker's buffer.
func decodeInto(p voicePkt, dec []byte) []byte {
	if vcDeaf() {
		return dec
	}
	var samples []int16
	switch p.data[0] {
	case codecSteam:
		r, n := decompressVoice(p.data[1:], dec, mixRate)
		if r == voiceBufferTooSmall && n > uint32(len(dec)) && n < 1<<20 {
			dec = make([]byte, n)
			r, n = decompressVoice(p.data[1:], dec, mixRate)
		}
		if r != voiceOK {
			return dec
		}
		samples = bytesToPCM(dec[:n])
	case codecADPCM:
		samples = adpcmDecode(p.data[1:])
	case codecULaw:
		samples = make([]int16, len(p.data)-1)
		for i, b := range p.data[1:] {
			samples[i] = ulawDecode(b)
		}
	}
	if len(samples) > 0 {
		addSpeakerPCM(p.from, samples)
	}
	return dec
}

func addSpeakerPCM(id uint64, samples []int16) {
	vc.Lock()
	defer vc.Unlock()
	if vc.speakers == nil {
		return
	}
	s := vc.speakers[id]
	if s == nil {
		s = &speaker{}
		vc.speakers[id] = s
	}
	s.pcm = appendCapped(s.pcm, samples, mixRate*maxBufferMs/1000)
	s.lastAudio = time.Now()
}

func vcDeaf() bool {
	vc.Lock()
	defer vc.Unlock()
	return vc.deaf
}

func vcMuted() bool {
	vc.Lock()
	defer vc.Unlock()
	return vc.muted
}

// appendCapped appends and drops the oldest samples beyond max.
func appendCapped(buf, add []int16, max int) []int16 {
	buf = append(buf, add...)
	if len(buf) > max {
		buf = append(buf[:0], buf[len(buf)-max:]...)
	}
	return buf
}

// mixFrame sums every speaker into frame (silence if nobody talks).
//   - a speaker starts once prebufferMs is buffered (rides out network
//     jitter) and fades in over a few ms;
//   - if their audio runs dry mid-frame, the rest fades out instead of
//     cutting off (a hard cut is the "crackle" you hear);
//   - if too much is buffered (clock drift, a burst after a hiccup), it is
//     played 2% faster until latency is back down, instead of skipping.
func mixFrame(frame []int16, speakers map[uint64]*speaker, volume map[uint64]float32, deaf bool, master float32) {
	acc := make([]float32, len(frame))
	if !deaf {
		n := len(frame)
		pre := mixRate * prebufferMs / 1000
		lag := mixRate * catchUpMs / 1000
		for id, s := range speakers {
			if !s.started {
				if len(s.pcm) < pre {
					continue
				}
				s.started, s.fade = true, 0
			}
			v, ok := volume[id]
			if !ok {
				v = 1
			}
			v *= master
			take := n // source samples for this frame
			if len(s.pcm) > lag {
				take = n + n/50
			}
			if take > len(s.pcm) { // running dry: play what's left, fading out
				left := len(s.pcm)
				for i := 0; i < left; i++ {
					g := s.fade * float32(min(left-i, fadeSamples)) / fadeSamples
					acc[i] += float32(s.pcm[i]) * v * g
				}
				s.pcm = s.pcm[:0]
				s.started = false
				continue
			}
			for i := 0; i < n; i++ {
				acc[i] += float32(s.pcm[i*take/n]) * v * s.fade
				if s.fade < 1 {
					s.fade = min(1, s.fade+1.0/fadeSamples)
				}
			}
			s.pcm = s.pcm[take:]
		}
	}
	for i, x := range acc {
		frame[i] = int16(clamp16(int(x)))
	}
}
