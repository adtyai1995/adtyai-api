package common

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// -----------------------------------------------------------------------------
// Synthetic Audio Builders
// -----------------------------------------------------------------------------

type wavChunkSpec struct {
	id   string
	data []byte
}

func buildWAVFmt(audioFormat, channels uint16, sampleRate, byteRate uint32, blockAlign, bitsPerSample uint16) []byte {
	buf := make([]byte, 16)
	binary.LittleEndian.PutUint16(buf[0:2], audioFormat)
	binary.LittleEndian.PutUint16(buf[2:4], channels)
	binary.LittleEndian.PutUint32(buf[4:8], sampleRate)
	binary.LittleEndian.PutUint32(buf[8:12], byteRate)
	binary.LittleEndian.PutUint16(buf[12:14], blockAlign)
	binary.LittleEndian.PutUint16(buf[14:16], bitsPerSample)
	return buf
}

func buildWAVExtensibleFmt(subFormat, channels uint16, sampleRate, byteRate uint32, blockAlign, bitsPerSample, validBits uint16) []byte {
	buf := make([]byte, 40)
	binary.LittleEndian.PutUint16(buf[0:2], 0xFFFE)
	binary.LittleEndian.PutUint16(buf[2:4], channels)
	binary.LittleEndian.PutUint32(buf[4:8], sampleRate)
	binary.LittleEndian.PutUint32(buf[8:12], byteRate)
	binary.LittleEndian.PutUint16(buf[12:14], blockAlign)
	binary.LittleEndian.PutUint16(buf[14:16], bitsPerSample)
	binary.LittleEndian.PutUint16(buf[16:18], 22) // cbSize
	binary.LittleEndian.PutUint16(buf[18:20], validBits)
	binary.LittleEndian.PutUint32(buf[20:24], 0x03) // channel mask
	// KSDATAFORMAT_SUBTYPE_PCM / IEEE_FLOAT GUID prefix
	binary.LittleEndian.PutUint16(buf[24:26], subFormat)
	copy(buf[26:40], []byte{0x00, 0x00, 0x00, 0x00, 0x10, 0x00, 0x80, 0x00, 0x00, 0xAA, 0x00, 0x38, 0x9B, 0x71})
	return buf
}

func buildWAVFromChunks(chunks []wavChunkSpec) []byte {
	var body bytes.Buffer
	body.WriteString("WAVE")
	for _, ch := range chunks {
		body.WriteString(ch.id)
		var sz [4]byte
		binary.LittleEndian.PutUint32(sz[:], uint32(len(ch.data)))
		body.Write(sz[:])
		body.Write(ch.data)
		if len(ch.data)%2 == 1 {
			body.WriteByte(0)
		}
	}
	var out bytes.Buffer
	out.WriteString("RIFF")
	var riffSize [4]byte
	binary.LittleEndian.PutUint32(riffSize[:], uint32(body.Len()))
	out.Write(riffSize[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

func buildStandardPCMWAV(sampleRate uint32, channels, bitsPerSample uint16, durationSec float64) []byte {
	bytesPerSample := uint32(bitsPerSample / 8)
	blockAlign := channels * uint16(bytesPerSample)
	byteRate := sampleRate * uint32(blockAlign)
	dataSize := int(math.Round(durationSec * float64(byteRate)))
	fmtChunk := buildWAVFmt(1, channels, sampleRate, byteRate, blockAlign, bitsPerSample)
	return buildWAVFromChunks([]wavChunkSpec{
		{id: "fmt ", data: fmtChunk},
		{id: "data", data: make([]byte, dataSize)},
	})
}

func encodeAIFFExtended80(v float64) [10]byte {
	var out [10]byte
	if v == 0 {
		return out
	}
	sign := uint16(0)
	if v < 0 {
		sign = 0x8000
		v = -v
	}
	frac, exp := math.Frexp(v) // v = frac * 2^exp, 0.5 <= frac < 1.0
	// Normalize to [1.0, 2.0): mantissa = frac * 2^64, exponent = exp - 1.
	biasedExp := uint16(exp - 1 + 16383)
	mantissa := uint64(math.Ldexp(frac, 64))
	binary.BigEndian.PutUint16(out[0:2], sign|biasedExp)
	binary.BigEndian.PutUint64(out[2:10], mantissa)
	return out
}

type iffChunkSpec struct {
	id           string
	declaredSize uint32
	useDeclared  bool
	data         []byte
}

func buildAIFFFromChunks(formType string, chunks []iffChunkSpec) []byte {
	var body bytes.Buffer
	body.WriteString(formType)
	for _, ch := range chunks {
		body.WriteString(ch.id)
		var sz [4]byte
		sizeVal := uint32(len(ch.data))
		if ch.useDeclared {
			sizeVal = ch.declaredSize
		}
		binary.BigEndian.PutUint32(sz[:], sizeVal)
		body.Write(sz[:])
		body.Write(ch.data)
		if len(ch.data)%2 == 1 {
			body.WriteByte(0)
		}
	}
	var out bytes.Buffer
	out.WriteString("FORM")
	var formSize [4]byte
	binary.BigEndian.PutUint32(formSize[:], uint32(body.Len()))
	out.Write(formSize[:])
	out.Write(body.Bytes())
	return out.Bytes()
}

func buildAIFFCommChunk(channels uint16, numFrames uint32, bitDepth uint16, sampleRate float64, compressionType string) []byte {
	size := 18
	if compressionType != "" {
		size = 24 // 18 + 4-byte compressionType + 2-byte Pascal name ("\x00\x00")
	}
	buf := make([]byte, size)
	binary.BigEndian.PutUint16(buf[0:2], channels)
	binary.BigEndian.PutUint32(buf[2:6], numFrames)
	binary.BigEndian.PutUint16(buf[6:8], bitDepth)
	ext := encodeAIFFExtended80(sampleRate)
	copy(buf[8:18], ext[:])
	if compressionType != "" {
		copy(buf[18:22], compressionType)
	}
	return buf
}

func buildAIFFSSNDChunk(offset, blockSize uint32, pcmBytes int) []byte {
	buf := make([]byte, 8+int(offset)+pcmBytes)
	binary.BigEndian.PutUint32(buf[0:4], offset)
	binary.BigEndian.PutUint32(buf[4:8], blockSize)
	return buf
}

func encodeFLACUTF8(v uint64) []byte {
	switch {
	case v < 0x80:
		return []byte{byte(v)}
	case v < 0x800:
		return []byte{
			0xC0 | byte(v>>6),
			0x80 | byte(v&0x3F),
		}
	case v < 0x10000:
		return []byte{
			0xE0 | byte(v>>12),
			0x80 | byte((v>>6)&0x3F),
			0x80 | byte(v&0x3F),
		}
	case v < 0x200000:
		return []byte{
			0xF0 | byte(v>>18),
			0x80 | byte((v>>12)&0x3F),
			0x80 | byte((v>>6)&0x3F),
			0x80 | byte(v&0x3F),
		}
	case v < 0x4000000:
		return []byte{
			0xF8 | byte(v>>24),
			0x80 | byte((v>>18)&0x3F),
			0x80 | byte((v>>12)&0x3F),
			0x80 | byte((v>>6)&0x3F),
			0x80 | byte(v&0x3F),
		}
	case v < 0x80000000:
		return []byte{
			0xFC | byte(v>>30),
			0x80 | byte((v>>24)&0x3F),
			0x80 | byte((v>>18)&0x3F),
			0x80 | byte((v>>12)&0x3F),
			0x80 | byte((v>>6)&0x3F),
			0x80 | byte(v&0x3F),
		}
	default:
		return []byte{
			0xFE,
			0x80 | byte((v>>30)&0x3F),
			0x80 | byte((v>>24)&0x3F),
			0x80 | byte((v>>18)&0x3F),
			0x80 | byte((v>>12)&0x3F),
			0x80 | byte((v>>6)&0x3F),
			0x80 | byte(v&0x3F),
		}
	}
}

func buildFLACStreamInfo(minBlock, maxBlock uint16, sampleRate uint32, channels, bitsPerSample int, totalSamples uint64) []byte {
	info := make([]byte, 34)
	binary.BigEndian.PutUint16(info[0:2], minBlock)
	binary.BigEndian.PutUint16(info[2:4], maxBlock)
	// Bytes 10..17: 20-bit sampleRate | 3-bit (channels-1) | 5-bit (bps-1) | 36-bit totalSamples
	ch := byte((channels - 1) & 0x07)
	bps := byte((bitsPerSample - 1) & 0x1F)
	info[10] = byte(sampleRate >> 12)
	info[11] = byte(sampleRate >> 4)
	info[12] = byte((sampleRate&0x0F)<<4) | (ch << 1) | ((bps >> 4) & 0x01)
	info[13] = ((bps & 0x0F) << 4) | byte((totalSamples>>32)&0x0F)
	info[14] = byte(totalSamples >> 24)
	info[15] = byte(totalSamples >> 16)
	info[16] = byte(totalSamples >> 8)
	info[17] = byte(totalSamples)
	return info
}

func appendFLACMetadataBlock(dst *bytes.Buffer, isLast bool, blockType byte, payload []byte) {
	b0 := blockType & 0x7F
	if isLast {
		b0 |= 0x80
	}
	n := len(payload)
	dst.Write([]byte{b0, byte(n >> 16), byte(n >> 8), byte(n)})
	dst.Write(payload)
}

func buildFLACFrame(variableBlockSize bool, bsCode, srCode, chCode, bpsCode byte, number uint64, extraBS []byte, extraSR []byte, bodyLen int) []byte {
	var hdr bytes.Buffer
	b1 := byte(0xF8)
	if variableBlockSize {
		b1 = 0xF9
	}
	hdr.WriteByte(0xFF)
	hdr.WriteByte(b1)
	hdr.WriteByte((bsCode << 4) | (srCode & 0x0F))
	hdr.WriteByte((chCode << 4) | ((bpsCode & 0x07) << 1))
	hdr.Write(encodeFLACUTF8(number))
	hdr.Write(extraBS)
	hdr.Write(extraSR)
	crc := flacCRC8(hdr.Bytes())
	hdr.WriteByte(crc)
	if bodyLen < 4 {
		bodyLen = 4
	}
	// Fill payload with non-0xFF bytes so synthetic payload doesn't accidentally mimic a frame sync.
	hdr.Write(bytes.Repeat([]byte{0x42}, bodyLen))
	return hdr.Bytes()
}

func buildID3v2Tag(major, rev, flags byte, payloadSize int) []byte {
	var out bytes.Buffer
	out.WriteString("ID3")
	out.WriteByte(major)
	out.WriteByte(rev)
	out.WriteByte(flags)
	out.WriteByte(byte((payloadSize >> 21) & 0x7F))
	out.WriteByte(byte((payloadSize >> 14) & 0x7F))
	out.WriteByte(byte((payloadSize >> 7) & 0x7F))
	out.WriteByte(byte(payloadSize & 0x7F))
	out.Write(bytes.Repeat([]byte{0x00}, payloadSize))
	if flags&0x10 != 0 {
		// ID3v2.4 10-byte footer
		out.WriteString("3DI")
		out.Write(make([]byte, 7))
	}
	return out.Bytes()
}

func buildMP3Frame(version, layer, bitrateIdx, sampleRateIdx, padding, channelMode int, hasCRC bool, mutate func([]byte)) []byte {
	var hdr [4]byte
	hdr[0] = 0xFF
	protBit := 1
	if hasCRC {
		protBit = 0
	}
	hdr[1] = 0xE0 | byte((version&0x03)<<3) | byte((layer&0x03)<<1) | byte(protBit)
	hdr[2] = byte((bitrateIdx&0x0F)<<4) | byte((sampleRateIdx&0x03)<<2) | byte((padding&0x01)<<1)
	hdr[3] = byte((channelMode & 0x03) << 6)
	parsed, ok := parseMP3FrameHeader(hdr[:])
	if !ok {
		panic("invalid synthetic mp3 frame parameters")
	}
	frame := make([]byte, parsed.frameSize)
	copy(frame[:4], hdr[:])
	if mutate != nil {
		mutate(frame)
	}
	return frame
}

// repeatingReadSeeker emulates an arbitrarily large seekable stream backed by a
// small repeating pattern without allocating gigabytes of test memory.
type repeatingReadSeeker struct {
	prefix  []byte
	pattern []byte
	size    int64
	pos     int64
}

func (r *repeatingReadSeeker) Read(p []byte) (int, error) {
	if r.pos >= r.size {
		return 0, io.EOF
	}
	remain := r.size - r.pos
	if int64(len(p)) > remain {
		p = p[:remain]
	}
	written := 0
	if r.pos < int64(len(r.prefix)) {
		n := copy(p, r.prefix[r.pos:])
		r.pos += int64(n)
		written += n
		p = p[n:]
	}
	if len(p) > 0 && len(r.pattern) > 0 {
		patLen := int64(len(r.pattern))
		for len(p) > 0 {
			off := (r.pos - int64(len(r.prefix))) % patLen
			n := copy(p, r.pattern[off:])
			r.pos += int64(n)
			written += n
			p = p[n:]
		}
	}
	if written == 0 {
		return 0, io.EOF
	}
	return written, nil
}

func (r *repeatingReadSeeker) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = r.pos + offset
	case io.SeekEnd:
		next = r.size + offset
	default:
		return 0, io.ErrUnexpectedEOF
	}
	if next < 0 {
		return 0, io.ErrUnexpectedEOF
	}
	r.pos = next
	return next, nil
}

// cancelingReadSeeker cancels ctx after a configured number of Read calls.
type cancelingReadSeeker struct {
	rs          io.ReadSeeker
	cancel      context.CancelFunc
	cancelAfter int
	reads       int
}

func (c *cancelingReadSeeker) Read(p []byte) (int, error) {
	c.reads++
	if c.reads >= c.cancelAfter {
		c.cancel()
	}
	return c.rs.Read(p)
}

func (c *cancelingReadSeeker) Seek(offset int64, whence int) (int64, error) {
	return c.rs.Seek(offset, whence)
}

// -----------------------------------------------------------------------------
// WAV Tests
// -----------------------------------------------------------------------------

func TestGetAudioDuration_WAV_FormatsAndAccuracy(t *testing.T) {
	t.Run("PCM 16-bit stereo 44.1kHz", func(t *testing.T) {
		data := buildStandardPCMWAV(44100, 2, 16, 2.5)
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 2.5, dur, 1e-6)
	})

	t.Run("PCM 24-bit mono 48kHz uppercase ext", func(t *testing.T) {
		data := buildStandardPCMWAV(48000, 1, 24, 1.25)
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".WAV")
		require.NoError(t, err)
		assert.InDelta(t, 1.25, dur, 1e-6)
	})

	t.Run("IEEE Float 32-bit stereo 48kHz with odd JUNK and trailing LIST/INFO", func(t *testing.T) {
		fmtChunk := buildWAVFmt(3, 2, 48000, 48000*2*4, 8, 32)
		pcmBytes := 48000 * 2 * 4 * 3 // 3.0s
		data := buildWAVFromChunks([]wavChunkSpec{
			{id: "JUNK", data: []byte("12345")}, // odd length -> 1 pad byte
			{id: "fmt ", data: fmtChunk},
			{id: "data", data: make([]byte, pcmBytes)},
			{id: "LIST", data: []byte("INFOINAM\x05\x00\x00\x00test\x00")}, // valid trailing metadata chunk
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 3.0, dur, 1e-6)
	})

	t.Run("WAVEFORMATEXTENSIBLE 40-byte fmt chunk", func(t *testing.T) {
		fmtChunk := buildWAVExtensibleFmt(1, 2, 48000, 48000*2*3, 6, 24, 24)
		pcmBytes := 48000 * 2 * 3 * 2 // 2.0s
		data := buildWAVFromChunks([]wavChunkSpec{
			{id: "fmt ", data: fmtChunk},
			{id: "data", data: make([]byte, pcmBytes)},
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 2.0, dur, 1e-6)
	})

	t.Run("mu-law 8kHz mono and ADPCM with fact chunk", func(t *testing.T) {
		mulaw := buildWAVFromChunks([]wavChunkSpec{
			{id: "fmt ", data: buildWAVFmt(7, 1, 8000, 8000, 1, 8)},
			{id: "data", data: make([]byte, 12000)}, // 1.5s
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(mulaw), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 1.5, dur, 1e-6)

		var factData [4]byte
		binary.LittleEndian.PutUint32(factData[:], 16000) // 2.0s at 8000Hz
		adpcm := buildWAVFromChunks([]wavChunkSpec{
			{id: "fmt ", data: buildWAVFmt(17, 1, 8000, 4055, 256, 4)},
			{id: "fact", data: factData[:]},
			{id: "data", data: make([]byte, 8110)}, // ~2.0s
		})
		dur2, err := GetAudioDuration(context.Background(), bytes.NewReader(adpcm), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 2.0, dur2, 1e-3)
	})

	t.Run("data chunk before fmt chunk", func(t *testing.T) {
		fmtChunk := buildWAVFmt(1, 1, 16000, 32000, 2, 16)
		data := buildWAVFromChunks([]wavChunkSpec{
			{id: "data", data: make([]byte, 32000*4)}, // 4.0s
			{id: "fmt ", data: fmtChunk},
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 4.0, dur, 1e-6)
	})

	t.Run("streaming WAV with data size 0 and 0xFFFFFFFF", func(t *testing.T) {
		for _, sentinel := range []uint32{0, 0xFFFFFFFF} {
			raw := buildStandardPCMWAV(24000, 1, 16, 2.0)
			// Overwrite data chunk size at offset 40..44 (standard 44-byte header).
			binary.LittleEndian.PutUint32(raw[40:44], sentinel)
			dur, err := GetAudioDuration(context.Background(), bytes.NewReader(raw), ".wav")
			require.NoError(t, err)
			assert.InDelta(t, 2.0, dur, 1e-6)
		}
	})
}

func TestGetAudioDuration_WAV_SecurityAndErrors(t *testing.T) {
	t.Run("spoofed tiny data chunk size in front of raw PCM is defeated", func(t *testing.T) {
		raw := buildStandardPCMWAV(16000, 1, 16, 5.0)
		// Spoof data chunk size to 32 bytes (0.001s) while keeping 5s of non-RIFF PCM bytes.
		binary.LittleEndian.PutUint32(raw[40:44], 32)
		for i := 44 + 32; i < len(raw); i++ {
			raw[i] = 0xAA // non-ASCII PCM bytes
		}
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(raw), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 5.0, dur, 1e-6)
	})

	t.Run("spoofed inflated ByteRate in PCM fmt chunk is defeated", func(t *testing.T) {
		// Real: 16kHz mono 16-bit -> 32000 B/s. Attacker inflates ByteRate to 3,200,000 B/s.
		fmtChunk := buildWAVFmt(1, 1, 16000, 3200000, 2, 16)
		data := buildWAVFromChunks([]wavChunkSpec{
			{id: "fmt ", data: fmtChunk},
			{id: "data", data: make([]byte, 32000*3)}, // 3.0s
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 3.0, dur, 1e-6)
	})

	t.Run("truncated and malformed WAV inputs fail", func(t *testing.T) {
		valid := buildStandardPCMWAV(44100, 2, 16, 1.0)
		badCases := []struct {
			name string
			data []byte
		}{
			{"empty", nil},
			{"too short", []byte("RIFF\x00\x00\x00\x00WAV")},
			{"wrong magic", []byte("XXXX\x24\x00\x00\x00WAVEfmt \x10\x00\x00\x00")},
			{"truncated fmt", valid[:24]},
			{"header only no audio bytes", valid[:44]},
			{"missing data chunk", buildWAVFromChunks([]wavChunkSpec{{id: "fmt ", data: buildWAVFmt(1, 2, 44100, 176400, 4, 16)}})},
			{"zero sampleRate", buildWAVFromChunks([]wavChunkSpec{
				{id: "fmt ", data: buildWAVFmt(1, 2, 0, 176400, 4, 16)},
				{id: "data", data: make([]byte, 100)},
			})},
			{"zero channels", buildWAVFromChunks([]wavChunkSpec{
				{id: "fmt ", data: buildWAVFmt(1, 0, 44100, 176400, 4, 16)},
				{id: "data", data: make([]byte, 100)},
			})},
		}
		for _, tc := range badCases {
			t.Run(tc.name, func(t *testing.T) {
				_, err := GetAudioDuration(context.Background(), bytes.NewReader(tc.data), ".wav")
				assert.Error(t, err)
			})
		}
	})

	t.Run("chunk count limit protects against DoS", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("RIFF\x00\x00\x00\x00WAVE")
		for range maxRIFFChunks + 5 {
			buf.WriteString("JUNK\x00\x00\x00\x00")
		}
		_, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".wav")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chunk limit")
	})
}

// -----------------------------------------------------------------------------
// AIFF / AIFC Tests
// -----------------------------------------------------------------------------

func TestParseAIFFExtended80(t *testing.T) {
	for _, rate := range []float64{8000, 11025, 16000, 22050, 24000, 32000, 44100, 48000, 96000, 192000} {
		enc := encodeAIFFExtended80(rate)
		got := parseAIFFExtended80(enc[:])
		assert.InDelta(t, rate, got, 1e-9, "rate=%v", rate)
	}
	assert.Equal(t, 0.0, parseAIFFExtended80([]byte{0, 1, 2}))
	assert.Equal(t, 0.0, parseAIFFExtended80(make([]byte, 10)))
	// Inf/NaN exponent (0x7FFF) must safely return 0.
	infBytes := []byte{0x7F, 0xFF, 0x80, 0, 0, 0, 0, 0, 0, 0}
	assert.Equal(t, 0.0, parseAIFFExtended80(infBytes))
}

func TestGetAudioDuration_AIFF_FormatsAndSecurity(t *testing.T) {
	t.Run("standard AIFF 44.1kHz stereo 16-bit with odd ANNO chunk", func(t *testing.T) {
		const frames = 44100 * 3 // 3.0s
		data := buildAIFFFromChunks("AIFF", []iffChunkSpec{
			{id: "ANNO", data: []byte("hello")}, // odd size -> padded
			{id: "COMM", data: buildAIFFCommChunk(2, frames, 16, 44100, "")},
			{id: "SSND", data: buildAIFFSSNDChunk(0, 0, frames*2*2)},
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".aiff")
		require.NoError(t, err)
		assert.InDelta(t, 3.0, dur, 1e-6)

		// .aif alias
		dur2, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".aif")
		require.NoError(t, err)
		assert.InDelta(t, 3.0, dur2, 1e-6)
	})

	t.Run("AIFC ulaw and compressed ima4", func(t *testing.T) {
		const frames = 8000 * 2 // 2.0s
		ulaw := buildAIFFFromChunks("AIFC", []iffChunkSpec{
			{id: "COMM", data: buildAIFFCommChunk(1, frames, 16, 8000, "ulaw")},
			{id: "SSND", data: buildAIFFSSNDChunk(0, 0, frames)},
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(ulaw), ".aifc")
		require.NoError(t, err)
		assert.InDelta(t, 2.0, dur, 1e-6)

		// Compressed AIFC (ima4): SSND byte count is smaller than uncompressed PCM, relies on COMM.numSampleFrames.
		ima4 := buildAIFFFromChunks("AIFC", []iffChunkSpec{
			{id: "COMM", data: buildAIFFCommChunk(1, 44100*4, 16, 44100, "ima4")},
			{id: "SSND", data: buildAIFFSSNDChunk(0, 0, 1024)},
		})
		dur2, err := GetAudioDuration(context.Background(), bytes.NewReader(ima4), ".aifc")
		require.NoError(t, err)
		assert.InDelta(t, 4.0, dur2, 1e-6)
	})

	t.Run("SSND with non-zero offset and trailing NAME chunk", func(t *testing.T) {
		const frames = 48000 * 2 // 2.0s
		data := buildAIFFFromChunks("AIFF", []iffChunkSpec{
			{id: "COMM", data: buildAIFFCommChunk(2, frames, 24, 48000, "")},
			{id: "SSND", data: buildAIFFSSNDChunk(16, 0, frames*2*3)},
			{id: "NAME", data: []byte("track-1")},
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".aiff")
		require.NoError(t, err)
		assert.InDelta(t, 2.0, dur, 1e-6)
	})

	t.Run("spoofed tiny COMM.numSampleFrames and SSND.chunkSize defeated", func(t *testing.T) {
		// Real PCM is 4.0s @ 16kHz mono 16-bit (128,000 bytes), but COMM claims 1 frame and SSND claims 16 bytes.
		pcmLen := 16000 * 2 * 4
		ssndData := buildAIFFSSNDChunk(0, 0, pcmLen)
		for i := 8; i < len(ssndData); i++ {
			ssndData[i] = 0xBB // non-ASCII raw PCM
		}
		data := buildAIFFFromChunks("AIFF", []iffChunkSpec{
			{id: "COMM", data: buildAIFFCommChunk(1, 1, 16, 16000, "")},
			{id: "SSND", declaredSize: 16, useDeclared: true, data: ssndData},
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".aiff")
		require.NoError(t, err)
		assert.InDelta(t, 4.0, dur, 1e-6)
	})

	t.Run("truncated and malformed AIFF inputs fail", func(t *testing.T) {
		badCases := [][]byte{
			nil,
			[]byte("FORM\x00\x00\x00\x04AIF"),
			[]byte("RIFF\x00\x00\x00\x04WAVE"),
			buildAIFFFromChunks("AIFF", []iffChunkSpec{{id: "ANNO", data: []byte("no comm")}}),
			buildAIFFFromChunks("AIFF", []iffChunkSpec{{id: "COMM", data: make([]byte, 10)}}), // truncated COMM
			buildAIFFFromChunks("AIFF", []iffChunkSpec{{id: "COMM", data: buildAIFFCommChunk(2, 0, 16, 44100, "")}}),
			buildAIFFFromChunks("AIFF", []iffChunkSpec{{id: "COMM", data: buildAIFFCommChunk(2, 1000, 16, 0, "")}}),
		}
		for i, bad := range badCases {
			_, err := GetAudioDuration(context.Background(), bytes.NewReader(bad), ".aiff")
			assert.Error(t, err, "case %d should fail", i)
		}
	})

	t.Run("AIFF chunk limit protects against DoS", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("FORM\x00\x00\x00\x00AIFF")
		for range maxAIFFChunks + 5 {
			buf.WriteString("ANNO\x00\x00\x00\x00")
		}
		_, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".aiff")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "chunk limit")
	})
}

// -----------------------------------------------------------------------------
// FLAC Tests
// -----------------------------------------------------------------------------

func TestGetAudioDuration_FLAC_FormatsAndSecurity(t *testing.T) {
	t.Run("standard STREAMINFO 44.1kHz with extra metadata blocks", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("fLaC")
		appendFLACMetadataBlock(&buf, false, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 44100*12))
		appendFLACMetadataBlock(&buf, false, 4, []byte("vorbis-comment-placeholder"))
		appendFLACMetadataBlock(&buf, true, 1, make([]byte, 64)) // PADDING
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".flac")
		require.NoError(t, err)
		assert.InDelta(t, 12.0, dur, 1e-6)
	})

	t.Run("36-bit large totalSamples > 2^32", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("fLaC")
		const totalSamples uint64 = (1 << 34) + 123456
		appendFLACMetadataBlock(&buf, true, 0, buildFLACStreamInfo(4096, 4096, 48000, 2, 24, totalSamples))
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".flac")
		require.NoError(t, err)
		assert.InDelta(t, float64(totalSamples)/48000.0, dur, 1e-6)
	})

	t.Run("streamed FLAC with totalSamples=0 counts fixed-blocksize frames via CRC-8", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("fLaC")
		appendFLACMetadataBlock(&buf, true, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 0))
		// 10 fixed-blocksize frames of 4096 samples (bsCode=12, srCode=9=44.1kHz, chCode=10=mid/side stereo, bpsCode=4=16-bit)
		// plus a final shorter frame of 1152 samples (bsCode=3).
		for i := range uint64(10) {
			buf.Write(buildFLACFrame(false, 12, 9, 10, 4, i, nil, nil, 16))
		}
		buf.Write(buildFLACFrame(false, 3, 0, 1, 0, 10, nil, nil, 12))
		expected := float64(10*4096+1152) / 44100.0
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".flac")
		require.NoError(t, err)
		assert.InDelta(t, expected, dur, 1e-6)
	})

	t.Run("variable-blocksize FLAC with totalSamples=0 and custom 16-bit blocksize", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("fLaC")
		appendFLACMetadataBlock(&buf, true, 0, buildFLACStreamInfo(576, 4608, 48000, 1, 16, 0))
		// Frame 0: sample 0, 1152 samples (bsCode=3)
		buf.Write(buildFLACFrame(true, 3, 10, 0, 4, 0, nil, nil, 12))
		// Frame 1: sample 1152, 4096 samples (bsCode=12)
		buf.Write(buildFLACFrame(true, 12, 10, 0, 4, 1152, nil, nil, 12))
		// Frame 2: sample 5248, custom 16-bit blocksize = 3000 (bsCode=7, encoded as 2999)
		var bs16 [2]byte
		binary.BigEndian.PutUint16(bs16[:], 2999)
		buf.Write(buildFLACFrame(true, 7, 10, 0, 4, 5248, bs16[:], nil, 12))

		expected := float64(1152+4096+3000) / 48000.0
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".flac")
		require.NoError(t, err)
		assert.InDelta(t, expected, dur, 1e-6)
	})

	t.Run("spoofed tiny STREAMINFO.totalSamples=1 defeated by frame scan", func(t *testing.T) {
		var buf bytes.Buffer
		buf.WriteString("fLaC")
		appendFLACMetadataBlock(&buf, true, 0, buildFLACStreamInfo(4096, 4096, 16000, 1, 16, 1))
		for i := range uint64(20) {
			buf.Write(buildFLACFrame(false, 12, 5, 0, 4, i, nil, nil, 10))
		}
		expected := float64(20*4096) / 16000.0
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".flac")
		require.NoError(t, err)
		assert.InDelta(t, expected, dur, 1e-6)
	})

	t.Run("truncated, malformed, and oversized FLAC inputs fail", func(t *testing.T) {
		// Wrong magic
		_, err := GetAudioDuration(context.Background(), bytes.NewReader([]byte("NOPE12345678")), ".flac")
		assert.Error(t, err)

		// Truncated STREAMINFO
		_, err = GetAudioDuration(context.Background(), bytes.NewReader([]byte("fLaC\x80\x00\x00\x22short")), ".flac")
		assert.Error(t, err)

		// First block not STREAMINFO (type 1 = PADDING)
		var nonStreamInfo bytes.Buffer
		nonStreamInfo.WriteString("fLaC")
		appendFLACMetadataBlock(&nonStreamInfo, true, 1, make([]byte, 34))
		_, err = GetAudioDuration(context.Background(), bytes.NewReader(nonStreamInfo.Bytes()), ".flac")
		assert.Error(t, err)

		// SampleRate = 0
		var zeroSR bytes.Buffer
		zeroSR.WriteString("fLaC")
		appendFLACMetadataBlock(&zeroSR, true, 0, buildFLACStreamInfo(4096, 4096, 0, 2, 16, 44100))
		_, err = GetAudioDuration(context.Background(), bytes.NewReader(zeroSR.Bytes()), ".flac")
		assert.Error(t, err)

		// totalSamples = 0 with no audio frames
		var noFrames bytes.Buffer
		noFrames.WriteString("fLaC")
		appendFLACMetadataBlock(&noFrames, true, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 0))
		_, err = GetAudioDuration(context.Background(), bytes.NewReader(noFrames.Bytes()), ".flac")
		assert.Error(t, err)

		// totalSamples = 0 with corrupt frame (bad CRC-8)
		var badCRC bytes.Buffer
		badCRC.WriteString("fLaC")
		appendFLACMetadataBlock(&badCRC, true, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 0))
		f := buildFLACFrame(false, 12, 9, 1, 4, 0, nil, nil, 12)
		f[5] ^= 0xFF // corrupt CRC-8
		badCRC.Write(f)
		_, err = GetAudioDuration(context.Background(), bytes.NewReader(badCRC.Bytes()), ".flac")
		assert.Error(t, err)

		// Truncated metadata block
		var truncMeta bytes.Buffer
		truncMeta.WriteString("fLaC")
		appendFLACMetadataBlock(&truncMeta, false, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 44100))
		truncMeta.Write([]byte{0x81, 0x00, 0x01, 0x00}) // declares 256 bytes, only 4 provided
		truncMeta.Write([]byte{0, 0, 0, 0})
		_, err = GetAudioDuration(context.Background(), bytes.NewReader(truncMeta.Bytes()), ".flac")
		assert.Error(t, err)

		// Metadata block count limit exceeded
		var manyMeta bytes.Buffer
		manyMeta.WriteString("fLaC")
		appendFLACMetadataBlock(&manyMeta, false, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 44100))
		for range maxFLACMetadataBlocks + 2 {
			appendFLACMetadataBlock(&manyMeta, false, 1, nil)
		}
		_, err = GetAudioDuration(context.Background(), bytes.NewReader(manyMeta.Bytes()), ".flac")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "metadata block limit")

		// Oversized streamed FLAC (totalSamples=0) > 64 MiB rejected cleanly without OOM
		var prefix bytes.Buffer
		prefix.WriteString("fLaC")
		appendFLACMetadataBlock(&prefix, true, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 0))
		prefix.Write(buildFLACFrame(false, 12, 9, 1, 4, 0, nil, nil, 16))
		oversized := &repeatingReadSeeker{
			prefix:  prefix.Bytes(),
			pattern: bytes.Repeat([]byte{0x11}, 4096),
			size:    maxFLACReadBytes + 4096,
		}
		_, err = GetAudioDuration(context.Background(), oversized, ".flac")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read limit")
	})
}

// -----------------------------------------------------------------------------
// MP3 Tests
// -----------------------------------------------------------------------------

func TestGetAudioDuration_MP3_CBR_VBR_Layers_And_Tags(t *testing.T) {
	t.Run("MPEG1 Layer III CBR 128kbps 44.1kHz with padding mix", func(t *testing.T) {
		var buf bytes.Buffer
		for i := range 50 {
			buf.Write(buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, i%2, 0, false, nil))
		}
		expected := float64(50*1152) / 44100.0
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, expected, dur, 1e-6)
	})

	t.Run("MPEG1 Layer III VBR without Xing header (varying bitrates)", func(t *testing.T) {
		var buf bytes.Buffer
		bitrates := []int{5, 9, 11, 14, 7, 10, 12, 3} // 64..320 kbps
		for _, bi := range bitrates {
			buf.Write(buildMP3Frame(mp3Version1, mp3LayerIII, bi, 1, 0, 1, false, nil)) // 48kHz
		}
		expected := float64(len(bitrates)*1152) / 48000.0
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, expected, dur, 1e-6)
	})

	t.Run("MPEG1 Layer I and Layer II", func(t *testing.T) {
		var l1 bytes.Buffer
		for i := range 20 {
			l1.Write(buildMP3Frame(mp3Version1, mp3LayerI, 4, 1, i%2, 0, false, nil)) // 128kbps, 48kHz, 384 samples/frame
		}
		dur1, err := GetAudioDuration(context.Background(), bytes.NewReader(l1.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(20*384)/48000.0, dur1, 1e-6)

		var l2 bytes.Buffer
		for i := range 15 {
			l2.Write(buildMP3Frame(mp3Version1, mp3LayerII, 10, 0, i%2, 0, false, nil)) // 192kbps, 44.1kHz, 1152 samples/frame
		}
		dur2, err := GetAudioDuration(context.Background(), bytes.NewReader(l2.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(15*1152)/44100.0, dur2, 1e-6)
	})

	t.Run("MPEG2 Layer III 24kHz and MPEG2.5 Layer III 8kHz", func(t *testing.T) {
		var m2 bytes.Buffer
		for range 25 {
			m2.Write(buildMP3Frame(mp3Version2, mp3LayerIII, 8, 1, 0, 3, false, nil)) // 64kbps, 24kHz, 576 samples/frame
		}
		dur2, err := GetAudioDuration(context.Background(), bytes.NewReader(m2.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(25*576)/24000.0, dur2, 1e-6)

		var m25 bytes.Buffer
		for range 10 {
			m25.Write(buildMP3Frame(mp3Version25, mp3LayerIII, 4, 2, 0, 3, false, nil)) // 32kbps, 8kHz, 576 samples/frame
		}
		dur25, err := GetAudioDuration(context.Background(), bytes.NewReader(m25.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(10*576)/8000.0, dur25, 1e-6)
	})

	t.Run("ID3v2.3 + ID3v2.4 with footer + leading junk with false sync + trailing ID3v1 & APEv2", func(t *testing.T) {
		var buf bytes.Buffer
		buf.Write(buildID3v2Tag(3, 0, 0x00, 128))
		buf.Write(buildID3v2Tag(4, 0, 0x10, 64)) // footer flag set (+10 bytes)
		// Leading junk containing a deceptive 0xFF 0xFB 0x90 0x00 false sync
		buf.Write([]byte{0x00, 0x11, 0xFF, 0xFB, 0x90, 0x00, 0x22, 0x33})
		for range 30 {
			buf.Write(buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil))
		}
		// Trailing ID3v1 tag (128 bytes starting with "TAG")
		id3v1 := make([]byte, 128)
		copy(id3v1[:3], "TAG")
		buf.Write(id3v1)

		expected := float64(30*1152) / 44100.0
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, expected, dur, 1e-6)

		// Also test trailing APEv2 tag
		var bufAPE bytes.Buffer
		for range 12 {
			bufAPE.Write(buildMP3Frame(mp3Version1, mp3LayerIII, 9, 1, 0, 0, false, nil))
		}
		bufAPE.WriteString("APETAGEX")
		bufAPE.Write(make([]byte, 64))
		durAPE, err := GetAudioDuration(context.Background(), bytes.NewReader(bufAPE.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(12*1152)/48000.0, durAPE, 1e-6)
	})

	t.Run("single-frame MP3 at EOF and with trailing ID3v1", func(t *testing.T) {
		one := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil)
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(one), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, 1152.0/44100.0, dur, 1e-6)

		withTag := append(append([]byte(nil), one...), append([]byte("TAG"), make([]byte, 125)...)...)
		dur2, err := GetAudioDuration(context.Background(), bytes.NewReader(withTag), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, 1152.0/44100.0, dur2, 1e-6)
	})

	t.Run("Xing, Info, and VBRI headers (stereo, mono, MPEG2, CRC)", func(t *testing.T) {
		// 1. MPEG1 Stereo Xing (offset 36)
		xingStereo := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, func(f []byte) {
			copy(f[36:40], "Xing")
			binary.BigEndian.PutUint32(f[40:44], 0x01)
			binary.BigEndian.PutUint32(f[44:48], 1000)
		})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(xingStereo), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(1000*1152)/44100.0, dur, 1e-6)

		// 2. MPEG1 Mono Info (offset 21) with ID3v2 prefix
		var infoMono bytes.Buffer
		infoMono.Write(buildID3v2Tag(3, 0, 0, 50))
		infoMono.Write(buildMP3Frame(mp3Version1, mp3LayerIII, 9, 1, 0, 3, false, func(f []byte) {
			copy(f[21:25], "Info")
			binary.BigEndian.PutUint32(f[25:29], 0x01)
			binary.BigEndian.PutUint32(f[29:33], 500)
		}))
		durInfo, err := GetAudioDuration(context.Background(), bytes.NewReader(infoMono.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(500*1152)/48000.0, durInfo, 1e-6)

		// 3. MPEG2 Mono Xing with CRC (offset 4+2+9 = 15)
		xingM2 := buildMP3Frame(mp3Version2, mp3LayerIII, 8, 1, 0, 3, true, func(f []byte) {
			copy(f[15:19], "Xing")
			binary.BigEndian.PutUint32(f[19:23], 0x01)
			binary.BigEndian.PutUint32(f[23:27], 800)
		})
		durM2, err := GetAudioDuration(context.Background(), bytes.NewReader(xingM2), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(800*576)/24000.0, durM2, 1e-6)

		// 4. Fraunhofer VBRI header (fixed offset 36, numFrames at +14..+18)
		vbri := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, func(f []byte) {
			copy(f[36:40], "VBRI")
			binary.BigEndian.PutUint32(f[36+14:36+18], 1234)
		})
		durVBRI, err := GetAudioDuration(context.Background(), bytes.NewReader(vbri), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(1234*1152)/44100.0, durVBRI, 1e-6)
	})
}

func TestGetAudioDuration_MP3_SecurityAndErrors(t *testing.T) {
	t.Run("spoofed tiny Xing numFrames=1 in front of large MP3 is defeated", func(t *testing.T) {
		var buf bytes.Buffer
		// Spoofed Xing claiming 1 frame, followed by 300 real 128kbps frames (~125 KB > 65536 + 1*1045)
		buf.Write(buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, func(f []byte) {
			copy(f[36:40], "Xing")
			binary.BigEndian.PutUint32(f[40:44], 0x01)
			binary.BigEndian.PutUint32(f[44:48], 1)
		}))
		frame := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil)
		for range 300 {
			buf.Write(frame)
		}
		expected := float64(300*1152) / 44100.0
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, expected, dur, 1e-6)
	})

	t.Run("truncated trailing frame counts complete frames only", func(t *testing.T) {
		var buf bytes.Buffer
		f := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil)
		for range 5 {
			buf.Write(f)
		}
		buf.Write(f[:50]) // truncated 6th frame
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(buf.Bytes()), ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(5*1152)/44100.0, dur, 1e-6)
	})

	t.Run("empty, garbage, truncated frame, and truncated ID3v2 fail", func(t *testing.T) {
		f := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil)
		truncID3 := buildID3v2Tag(3, 0, 0, 500)[:40]
		badCases := [][]byte{
			nil,
			bytes.Repeat([]byte("not-mp3-data"), 100),
			f[:20],
			truncID3,
		}
		for i, bad := range badCases {
			_, err := GetAudioDuration(context.Background(), bytes.NewReader(bad), ".mp3")
			assert.Error(t, err, "case %d should fail", i)
		}
	})

	t.Run("oversized ID3v2 header > 64 MiB rejected immediately", func(t *testing.T) {
		// 10-byte ID3v2 header claiming 80 MiB size
		const huge = 80 << 20
		hdr := []byte{
			'I', 'D', '3', 3, 0, 0,
			byte((huge >> 21) & 0x7F),
			byte((huge >> 14) & 0x7F),
			byte((huge >> 7) & 0x7F),
			byte(huge & 0x7F),
		}
		_, err := GetAudioDuration(context.Background(), bytes.NewReader(hdr), ".mp3")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read limit")
	})

	t.Run("oversized > 64 MiB MP3 stream rejected cleanly", func(t *testing.T) {
		f := buildMP3Frame(mp3Version1, mp3LayerIII, 14, 0, 0, 0, false, nil) // 320kbps, 1044B/frame
		rs := &repeatingReadSeeker{
			pattern: f,
			size:    maxMP3ReadBytes + int64(len(f))*2,
		}
		_, err := GetAudioDuration(context.Background(), rs, ".mp3")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "read limit")
	})

	t.Run("maxMP3Frames limit enforced before read limit", func(t *testing.T) {
		// Minimal 24-byte MPEG2 Layer III 8kbps 24kHz frame: 500,005 frames = ~12 MiB < 64 MiB.
		minFrame := buildMP3Frame(mp3Version2, mp3LayerIII, 1, 1, 0, 3, false, nil)
		require.Equal(t, 24, len(minFrame))
		rs := &repeatingReadSeeker{
			pattern: minFrame,
			size:    int64(len(minFrame)) * int64(maxMP3Frames+5),
		}
		_, err := GetAudioDuration(context.Background(), rs, ".mp3")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "frame limit")
	})
}

// -----------------------------------------------------------------------------
// Context Cancellation & General Dispatch Tests
// -----------------------------------------------------------------------------

func TestGetAudioDuration_ContextCancellationAndDispatch(t *testing.T) {
	t.Run("pre-canceled context fails immediately for all formats", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		wav := buildStandardPCMWAV(44100, 2, 16, 1.0)
		aiff := buildAIFFFromChunks("AIFF", []iffChunkSpec{
			{id: "COMM", data: buildAIFFCommChunk(2, 44100, 16, 44100, "")},
			{id: "SSND", data: buildAIFFSSNDChunk(0, 0, 44100*4)},
		})
		var flacBuf bytes.Buffer
		flacBuf.WriteString("fLaC")
		appendFLACMetadataBlock(&flacBuf, true, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 44100))
		mp3Frame := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil)

		cases := []struct {
			ext  string
			data []byte
		}{
			{".wav", wav},
			{".aiff", aiff},
			{".flac", flacBuf.Bytes()},
			{".mp3", mp3Frame},
		}
		for _, tc := range cases {
			_, err := GetAudioDuration(ctx, bytes.NewReader(tc.data), tc.ext)
			require.ErrorIs(t, err, context.Canceled, "ext=%s", tc.ext)
		}
	})

	t.Run("mid-stream context cancellation stops MP3 and FLAC scanning", func(t *testing.T) {
		ctxMP3, cancelMP3 := context.WithCancel(context.Background())
		defer cancelMP3()
		f := buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil)
		mp3RS := &cancelingReadSeeker{
			rs:          &repeatingReadSeeker{pattern: f, size: 10 << 20},
			cancel:      cancelMP3,
			cancelAfter: 3,
		}
		_, err := GetAudioDuration(ctxMP3, mp3RS, ".mp3")
		require.ErrorIs(t, err, context.Canceled)

		ctxFLAC, cancelFLAC := context.WithCancel(context.Background())
		defer cancelFLAC()
		var flacPrefix bytes.Buffer
		flacPrefix.WriteString("fLaC")
		appendFLACMetadataBlock(&flacPrefix, true, 0, buildFLACStreamInfo(4096, 4096, 44100, 2, 16, 0))
		flacPrefix.Write(buildFLACFrame(false, 12, 9, 1, 4, 0, nil, nil, 16))
		flacRS := &cancelingReadSeeker{
			rs: &repeatingReadSeeker{
				prefix:  flacPrefix.Bytes(),
				pattern: bytes.Repeat([]byte{0x22}, 4096),
				size:    10 << 20,
			},
			cancel:      cancelFLAC,
			cancelAfter: 4,
		}
		_, err = GetAudioDuration(ctxFLAC, flacRS, ".flac")
		require.ErrorIs(t, err, context.Canceled)
	})

	t.Run("nil context, unsupported ext, and webm", func(t *testing.T) {
		wav := buildStandardPCMWAV(16000, 1, 16, 1.0)
		//nolint:staticcheck // intentionally verify nil ctx fallback
		dur, err := GetAudioDuration(nil, bytes.NewReader(wav), ".wav")
		require.NoError(t, err)
		assert.InDelta(t, 1.0, dur, 1e-6)

		_, err = GetAudioDuration(context.Background(), bytes.NewReader(wav), ".webm")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "webm")

		_, err = GetAudioDuration(context.Background(), bytes.NewReader(wav), ".xyz")
		require.Error(t, err)
		assert.Contains(t, err.Error(), "unsupported")
	})

	t.Run("non-zero initial seek offset is rewound consistently", func(t *testing.T) {
		var mp3Buf bytes.Buffer
		for range 10 {
			mp3Buf.Write(buildMP3Frame(mp3Version1, mp3LayerIII, 9, 0, 0, 0, false, nil))
		}
		r := bytes.NewReader(mp3Buf.Bytes())
		_, err := r.Seek(100, io.SeekStart)
		require.NoError(t, err)

		dur, err := GetAudioDuration(context.Background(), r, ".mp3")
		require.NoError(t, err)
		assert.InDelta(t, float64(10*1152)/44100.0, dur, 1e-6)
	})
}

// mp4Box returns one ISO BMFF box: 32-bit size, four-character type, payload.
func mp4Box(boxType string, payload ...[]byte) []byte {
	body := bytes.Join(payload, nil)
	out := make([]byte, 8, 8+len(body))
	binary.BigEndian.PutUint32(out[0:4], uint32(8+len(body)))
	copy(out[4:8], boxType)
	return append(out, body...)
}

func mp4U32(values ...uint32) []byte {
	out := make([]byte, 4*len(values))
	for i, v := range values {
		binary.BigEndian.PutUint32(out[4*i:], v)
	}
	return out
}

// buildMinimalM4A builds the smallest file go-mp4's Probe accepts: one audio track whose
// time-to-sample table is given as (sampleCount, sampleDelta) pairs. The headers declare
// no duration, so the result can only come from the sample table.
func buildMinimalM4A(timescale uint32, stts ...[2]uint32) []byte {
	sttsPayload := mp4U32(0, uint32(len(stts)))
	for _, e := range stts {
		sttsPayload = append(sttsPayload, mp4U32(e[0], e[1])...)
	}
	tkhd := mp4Box("tkhd", make([]byte, 84))
	mdhdPayload := make([]byte, 24)
	binary.BigEndian.PutUint32(mdhdPayload[12:16], timescale)
	mdhd := mp4Box("mdhd", mdhdPayload)
	stbl := mp4Box("stbl",
		mp4Box("stts", sttsPayload),
		mp4Box("stsc", mp4U32(0, 1, 1, 1, 1)),
		mp4Box("stco", mp4U32(0, 1, 0)),
	)
	trak := mp4Box("trak", tkhd, mp4Box("mdia", mdhd, mp4Box("minf", stbl)))
	return bytes.Join([][]byte{
		mp4Box("ftyp", []byte("M4A "), mp4U32(0), []byte("M4A ")),
		mp4Box("moov", mp4Box("mvhd", make([]byte, 100)), trak),
	}, nil)
}

func TestGetAudioDuration_M4A_SampleTableBudget(t *testing.T) {
	t.Run("a normal sample table gives its duration", func(t *testing.T) {
		data := buildMinimalM4A(1000, [2]uint32{10, 100}, [2]uint32{5, 200})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".m4a")
		require.NoError(t, err)
		assert.InDelta(t, 2.0, dur, 1e-9)
	})

	// A tiny file can declare billions of samples in one stts entry. The parser must refuse it
	// from the table alone; letting it expand one object per sample exhausts the process.
	t.Run("a declared sample count beyond the budget is refused without expanding it", func(t *testing.T) {
		data := buildMinimalM4A(1000, [2]uint32{0xffffffff, 1})
		require.Less(t, len(data), 1024)
		_, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".m4a")
		require.Error(t, err)
		assert.ErrorIs(t, err, errM4ASampleBudgetExceeded)
	})

	t.Run("many entries cannot add up past the budget", func(t *testing.T) {
		const entries = 8
		pairs := make([][2]uint32, entries)
		for i := range pairs {
			pairs[i] = [2]uint32{maxM4ASamples / (entries - 1), 1}
		}
		data := buildMinimalM4A(1000, pairs...)
		_, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".mp4")
		assert.ErrorIs(t, err, errM4ASampleBudgetExceeded)
	})

	t.Run("a table exactly at the budget is still accepted", func(t *testing.T) {
		data := buildMinimalM4A(1000, [2]uint32{maxM4ASamples, 1})
		dur, err := GetAudioDuration(context.Background(), bytes.NewReader(data), ".m4a")
		require.NoError(t, err)
		assert.InDelta(t, float64(maxM4ASamples)/1000.0, dur, 1e-6)
	})
}
