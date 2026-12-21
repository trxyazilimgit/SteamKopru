package main

// IMA ADPCM (4 bits per sample) for voice captured from a chosen Windows
// microphone, where Steam's own codec can't be used. Every packet carries
// its starting predictor and step index, so a lost packet never corrupts
// the next one.
//
//   packet = predictor (int16 LE) + step index (1 byte) + nibbles (low first)

var adpcmIndex = [16]int{-1, -1, -1, -1, 2, 4, 6, 8, -1, -1, -1, -1, 2, 4, 6, 8}

var adpcmStep = [89]int{
	7, 8, 9, 10, 11, 12, 13, 14, 16, 17, 19, 21, 23, 25, 28, 31, 34, 37, 41, 45,
	50, 55, 60, 66, 73, 80, 88, 97, 107, 118, 130, 143, 157, 173, 190, 209, 230,
	253, 279, 307, 337, 371, 408, 449, 494, 544, 598, 658, 724, 796, 876, 963,
	1060, 1166, 1282, 1411, 1552, 1707, 1878, 2066, 2272, 2499, 2749, 3024, 3327,
	3660, 4026, 4428, 4871, 5358, 5894, 6484, 7132, 7845, 8630, 9493, 10442, 11487,
	12635, 13899, 15289, 16818, 18500, 20350, 22385, 24623, 27086, 29794, 32767,
}

type adpcmState struct {
	pred  int
	index int
}

func clamp16(v int) int {
	switch {
	case v > 32767:
		return 32767
	case v < -32768:
		return -32768
	}
	return v
}

func (s *adpcmState) step(nibble int) int {
	step := adpcmStep[s.index]
	diff := step >> 3
	if nibble&4 != 0 {
		diff += step
	}
	if nibble&2 != 0 {
		diff += step >> 1
	}
	if nibble&1 != 0 {
		diff += step >> 2
	}
	if nibble&8 != 0 {
		s.pred = clamp16(s.pred - diff)
	} else {
		s.pred = clamp16(s.pred + diff)
	}
	s.index += adpcmIndex[nibble]
	if s.index < 0 {
		s.index = 0
	} else if s.index > 88 {
		s.index = 88
	}
	return s.pred
}

func (s *adpcmState) encode(sample int) int {
	step := adpcmStep[s.index]
	diff := sample - s.pred
	nibble := 0
	if diff < 0 {
		nibble = 8
		diff = -diff
	}
	if diff >= step {
		nibble |= 4
		diff -= step
	}
	if diff >= step>>1 {
		nibble |= 2
		diff -= step >> 1
	}
	if diff >= step>>2 {
		nibble |= 1
	}
	s.step(nibble) // keep the decoder's view of the signal
	return nibble
}

// adpcmEncode packs PCM; st carries over between packets for continuity.
func adpcmEncode(pcm []int16, st *adpcmState) []byte {
	out := make([]byte, 3+(len(pcm)+1)/2)
	out[0], out[1], out[2] = byte(uint16(int16(st.pred))), byte(uint16(int16(st.pred))>>8), byte(st.index)
	for i, v := range pcm {
		n := st.encode(int(v))
		if i%2 == 0 {
			out[3+i/2] = byte(n)
		} else {
			out[3+i/2] |= byte(n << 4)
		}
	}
	return out
}

// adpcmDecode unpacks one packet (nil if malformed).
func adpcmDecode(b []byte) []int16 {
	if len(b) < 4 || b[2] > 88 {
		return nil
	}
	st := adpcmState{pred: int(int16(uint16(b[0]) | uint16(b[1])<<8)), index: int(b[2])}
	out := make([]int16, 0, (len(b)-3)*2)
	for _, x := range b[3:] {
		out = append(out, int16(st.step(int(x&0x0F))), int16(st.step(int(x>>4))))
	}
	return out
}

// ---------- G.711 mu-law ----------

const (
	ulawBias = 0x84
	ulawClip = 32635
)

func ulawEncode(sample int16) byte {
	v := int(sample)
	sign := 0
	if v < 0 {
		v, sign = -v, 0x80
	}
	if v > ulawClip {
		v = ulawClip
	}
	v += ulawBias
	exp := 7
	for mask := 0x4000; v&mask == 0 && exp > 0; mask >>= 1 {
		exp--
	}
	mant := (v >> (exp + 3)) & 0x0F
	return ^byte(sign | exp<<4 | mant)
}

func ulawDecode(u byte) int16 {
	u = ^u
	exp := int(u>>4) & 7
	v := ((int(u&0x0F) << 3) + ulawBias) << exp
	v -= ulawBias
	if u&0x80 != 0 {
		v = -v
	}
	return int16(v)
}
