package common

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/abema/go-mp4"
)

const (
	maxOpusSyncScanBytes  = 64 << 20 // 64 MiB cap for scanning in Ogg/Opus streams
	maxMP3ReadBytes       = 64 << 20 // 64 MiB cap for MP3 frame decoding
	maxMP3Frames          = 500000
	maxMP3ID3Tags         = 16
	maxFLACReadBytes      = 64 << 20 // 64 MiB cap for FLAC stream scanning
	maxFLACFrames         = 500000
	maxFLACMetadataBlocks = 1024
	maxRIFFChunks         = 4096
	maxAIFFChunks         = 4096
	maxOpusPages          = 65536
	oggSyncChunkSize      = 32 * 1024
	maxAACReadBytes       = 64 << 20 // 64 MiB cap for AAC ADTS frame parsing
	maxOggVorbisPages     = 500000
	// maxM4ASamples caps the samples one M4A/MP4 file may declare across all tracks in its stts
	// tables. go-mp4's Probe allocates one object per declared sample, so the declared count, not the
	// request size, decides memory use: about 6 hours of AAC or 9 hours of 30 fps video fits.
	maxM4ASamples = 1000000
)

var (
	errAudioReadLimitExceeded  = errors.New("audio read limit exceeded")
	errM4ASampleBudgetExceeded = errors.New("m4a/mp4 declares too many samples")
	oggPageMagic               = []byte("OggS")
	vorbisIdentHead            = []byte("\x01vorbis")
	aacSampleRates             = [16]int{
		96000, 88200, 64000, 48000,
		44100, 32000, 24000, 22050,
		16000, 12000, 11025, 8000,
		7350, 0, 0, 0,
	}
)

// GetAudioDuration 使用纯 Go 库获取音频文件的时长（秒）。
// 它不再依赖外部的 ffmpeg 或 ffprobe 程序。
func GetAudioDuration(ctx context.Context, f io.ReadSeeker, ext string) (duration float64, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if DebugEnabled {
		SysLog(LogText("GetAudioDuration: ext=%s", ext))
	}
	ext = strings.ToLower(ext)
	// 根据文件扩展名选择解析器
	switch ext {
	case ".mp3":
		duration, err = getMP3Duration(ctx, f)
	case ".wav":
		duration, err = getWAVDuration(f)
	case ".flac":
		duration, err = getFLACDuration(ctx, f)
	case ".m4a", ".mp4":
		duration, err = getM4ADuration(f)
	case ".ogg", ".oga", ".opus":
		duration, err = getOGGDuration(f)
		if err != nil {
			if ctx.Err() != nil {
				return 0, ctx.Err()
			}
			duration, err = getOpusDuration(ctx, f)
		}
	case ".aiff", ".aif", ".aifc":
		duration, err = getAIFFDuration(f)
	case ".webm":
		return 0, errors.New("webm duration parsing is not supported")
	case ".aac":
		duration, err = getAACDuration(f)
	default:
		return 0, fmt.Errorf("unsupported audio format: %s", ext)
	}
	if err == nil && (math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0) {
		return 0, fmt.Errorf("invalid audio duration: %v", duration)
	}
	if DebugEnabled {
		SysLog(LogText("GetAudioDuration: duration=%f", duration))
	}
	return duration, err
}

// audioSlidingReader provides bounded, constant-memory sliding-window scanning
// over an io.Reader with context-aware discarding and strict byte caps.
type audioSlidingReader struct {
	r         io.Reader
	buf       []byte
	start     int
	end       int
	pos       int64
	totalRead int64
	maxBytes  int64
	eof       bool
}

func newAudioSlidingReader(r io.Reader, bufSize int, maxBytes int64) *audioSlidingReader {
	if bufSize < 4096 {
		bufSize = 4096
	}
	return &audioSlidingReader{
		r:        r,
		buf:      make([]byte, bufSize),
		maxBytes: maxBytes,
	}
}

func (s *audioSlidingReader) available() int {
	return s.end - s.start
}

func (s *audioSlidingReader) bytes() []byte {
	return s.buf[s.start:s.end]
}

func (s *audioSlidingReader) consume(n int) {
	if n <= 0 {
		return
	}
	if n > s.available() {
		n = s.available()
	}
	s.start += n
	s.pos += int64(n)
	if s.start == s.end {
		s.start = 0
		s.end = 0
	}
}

func (s *audioSlidingReader) ensure(n int) error {
	if s.available() >= n {
		return nil
	}
	if s.eof {
		return io.EOF
	}
	if n > len(s.buf) {
		newSize := len(s.buf) * 2
		if newSize < n {
			newSize = n
		}
		next := make([]byte, newSize)
		copied := copy(next, s.buf[s.start:s.end])
		s.buf = next
		s.start = 0
		s.end = copied
	} else if len(s.buf)-s.end < n-s.available() {
		copied := copy(s.buf, s.buf[s.start:s.end])
		s.start = 0
		s.end = copied
	}

	for s.available() < n {
		remain := (s.maxBytes + 1) - s.totalRead
		if remain <= 0 {
			return errAudioReadLimitExceeded
		}
		toRead := len(s.buf) - s.end
		if int64(toRead) > remain {
			toRead = int(remain)
		}
		nr, err := s.r.Read(s.buf[s.end : s.end+toRead])
		if nr > 0 {
			s.end += nr
			s.totalRead += int64(nr)
			if s.totalRead > s.maxBytes {
				return errAudioReadLimitExceeded
			}
		}
		if err == io.EOF {
			s.eof = true
			break
		}
		if err != nil {
			return err
		}
		if nr == 0 {
			s.eof = true
			break
		}
	}
	if s.available() < n {
		return io.EOF
	}
	return nil
}

func (s *audioSlidingReader) discard(ctx context.Context, n int64) error {
	if n <= 0 {
		return nil
	}
	if avail := int64(s.available()); avail > 0 {
		take := n
		if take > avail {
			take = avail
		}
		s.consume(int(take))
		n -= take
	}
	if n == 0 {
		return nil
	}
	if n > s.maxBytes-s.totalRead {
		return errAudioReadLimitExceeded
	}
	for n > 0 {
		if err := ctx.Err(); err != nil {
			return err
		}
		toRead := int64(len(s.buf))
		if toRead > n {
			toRead = n
		}
		nr, err := s.r.Read(s.buf[:toRead])
		if nr > 0 {
			s.totalRead += int64(nr)
			s.pos += int64(nr)
			n -= int64(nr)
			if s.totalRead > s.maxBytes {
				return errAudioReadLimitExceeded
			}
		}
		if err == io.EOF {
			s.eof = true
			if n > 0 {
				return io.ErrUnexpectedEOF
			}
			return nil
		}
		if err != nil {
			return err
		}
		if nr == 0 {
			s.eof = true
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}

const (
	mp3Version25 = 0
	mp3Version2  = 2
	mp3Version1  = 3

	mp3LayerIII = 1
	mp3LayerII  = 2
	mp3LayerI   = 3
)

var (
	// MPEG bitrate tables (kbps), indexed by 4-bit bitrate index (0=free, 15=bad).
	mp3BitrateV1L1  = [16]int{0, 32, 64, 96, 128, 160, 192, 224, 256, 288, 320, 352, 384, 416, 448, 0}
	mp3BitrateV1L2  = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 384, 0}
	mp3BitrateV1L3  = [16]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320, 0}
	mp3BitrateV2L1  = [16]int{0, 32, 48, 56, 64, 80, 96, 112, 128, 144, 160, 176, 192, 224, 256, 0}
	mp3BitrateV2L23 = [16]int{0, 8, 16, 24, 32, 40, 48, 56, 64, 80, 96, 112, 128, 144, 160, 0}

	// MPEG sample rates (Hz), indexed by version (0=2.5, 2=2, 3=1) and 2-bit freq index.
	mp3SampleRateTable = [4][4]int{
		mp3Version25: {11025, 12000, 8000, 0},
		mp3Version2:  {22050, 24000, 16000, 0},
		mp3Version1:  {44100, 48000, 32000, 0},
	}
)

type mp3FrameHeader struct {
	version         int
	layer           int
	hasCRC          bool
	bitrateKbps     int
	sampleRate      int
	padding         int
	channelMode     int
	samplesPerFrame int
	frameSize       int
}

func parseMP3FrameHeader(b []byte) (mp3FrameHeader, bool) {
	if len(b) < 4 {
		return mp3FrameHeader{}, false
	}
	// 11-bit frame sync: all 1s.
	if b[0] != 0xFF || (b[1]&0xE0) != 0xE0 {
		return mp3FrameHeader{}, false
	}
	version := int((b[1] >> 3) & 0x03)
	layer := int((b[1] >> 1) & 0x03)
	hasCRC := (b[1] & 0x01) == 0
	bitrateIdx := int((b[2] >> 4) & 0x0F)
	sampleRateIdx := int((b[2] >> 2) & 0x03)
	padding := int((b[2] >> 1) & 0x01)
	channelMode := int((b[3] >> 6) & 0x03)

	if version == 1 || layer == 0 || bitrateIdx == 0 || bitrateIdx == 15 || sampleRateIdx == 3 {
		return mp3FrameHeader{}, false
	}
	sampleRate := mp3SampleRateTable[version][sampleRateIdx]
	if sampleRate <= 0 {
		return mp3FrameHeader{}, false
	}

	var bitrateKbps int
	var samplesPerFrame int
	var frameSize int
	switch layer {
	case mp3LayerI:
		samplesPerFrame = 384
		if version == mp3Version1 {
			bitrateKbps = mp3BitrateV1L1[bitrateIdx]
		} else {
			bitrateKbps = mp3BitrateV2L1[bitrateIdx]
		}
		frameSize = (12*(bitrateKbps*1000)/sampleRate + padding) * 4
	case mp3LayerII:
		samplesPerFrame = 1152
		if version == mp3Version1 {
			bitrateKbps = mp3BitrateV1L2[bitrateIdx]
		} else {
			bitrateKbps = mp3BitrateV2L23[bitrateIdx]
		}
		frameSize = 144*(bitrateKbps*1000)/sampleRate + padding
	case mp3LayerIII:
		if version == mp3Version1 {
			samplesPerFrame = 1152
			bitrateKbps = mp3BitrateV1L3[bitrateIdx]
			frameSize = 144*(bitrateKbps*1000)/sampleRate + padding
		} else {
			samplesPerFrame = 576
			bitrateKbps = mp3BitrateV2L23[bitrateIdx]
			frameSize = 72*(bitrateKbps*1000)/sampleRate + padding
		}
	default:
		return mp3FrameHeader{}, false
	}
	if bitrateKbps <= 0 || frameSize < 4 {
		return mp3FrameHeader{}, false
	}

	return mp3FrameHeader{
		version:         version,
		layer:           layer,
		hasCRC:          hasCRC,
		bitrateKbps:     bitrateKbps,
		sampleRate:      sampleRate,
		padding:         padding,
		channelMode:     channelMode,
		samplesPerFrame: samplesPerFrame,
		frameSize:       frameSize,
	}, true
}

func mp3MaxFrameSize(version, layer, sampleRate int) int {
	if sampleRate <= 0 {
		return 0
	}
	switch layer {
	case mp3LayerI:
		maxKbps := 256
		if version == mp3Version1 {
			maxKbps = 448
		}
		return (12*(maxKbps*1000)/sampleRate + 1) * 4
	case mp3LayerII:
		maxKbps := 160
		if version == mp3Version1 {
			maxKbps = 384
		}
		return 144*(maxKbps*1000)/sampleRate + 1
	case mp3LayerIII:
		if version == mp3Version1 {
			return 144*320000/sampleRate + 1
		}
		return 72*160000/sampleRate + 1
	default:
		return 0
	}
}

func parseID3v2Header(h []byte) (int64, bool) {
	if len(h) < 10 || h[0] != 'I' || h[1] != 'D' || h[2] != '3' {
		return 0, false
	}
	if h[3] == 0xFF || h[4] == 0xFF {
		return 0, false
	}
	if (h[6]|h[7]|h[8]|h[9])&0x80 != 0 {
		return 0, false
	}
	size := (int64(h[6]) << 21) | (int64(h[7]) << 14) | (int64(h[8]) << 7) | int64(h[9])
	if h[5]&0x10 != 0 { // ID3v2.4 footer flag (10 bytes)
		size += 10
	}
	return size, true
}

// parseMP3VBRHeader checks a Layer III frame for Xing, Info, or VBRI headers.
// Returns (numFrames, hasFrameCount, isVBRMetadataFrame).
func parseMP3VBRHeader(frame []byte, h mp3FrameHeader) (uint32, bool, bool) {
	if h.layer != mp3LayerIII {
		return 0, false, false
	}

	var sideInfoSize int
	if h.version == mp3Version1 {
		if h.channelMode == 3 {
			sideInfoSize = 17
		} else {
			sideInfoSize = 32
		}
	} else {
		if h.channelMode == 3 {
			sideInfoSize = 9
		} else {
			sideInfoSize = 17
		}
	}

	var xingOffsets [2]int
	numXingOffsets := 1
	if h.hasCRC {
		xingOffsets[0] = 4 + 2 + sideInfoSize
		xingOffsets[1] = 4 + sideInfoSize
		numXingOffsets = 2
	} else {
		xingOffsets[0] = 4 + sideInfoSize
	}

	for i := range numXingOffsets {
		off := xingOffsets[i]
		if off+8 > len(frame) {
			continue
		}
		tag := frame[off : off+4]
		if (tag[0] == 'X' && tag[1] == 'i' && tag[2] == 'n' && tag[3] == 'g') ||
			(tag[0] == 'I' && tag[1] == 'n' && tag[2] == 'f' && tag[3] == 'o') {
			flags := binary.BigEndian.Uint32(frame[off+4 : off+8])
			if flags&0x01 != 0 && off+12 <= len(frame) {
				numFrames := binary.BigEndian.Uint32(frame[off+8 : off+12])
				if numFrames > 0 {
					return numFrames, true, true
				}
			}
			return 0, false, true
		}
	}

	// Fraunhofer VBRI header sits at fixed offset 36 (4-byte header + 32 bytes).
	var vbriOffsets [2]int
	numVBRIOffsets := 1
	vbriOffsets[0] = 36
	if h.hasCRC {
		vbriOffsets[1] = 38
		numVBRIOffsets = 2
	}
	for i := range numVBRIOffsets {
		off := vbriOffsets[i]
		if off+18 > len(frame) {
			continue
		}
		tag := frame[off : off+4]
		if tag[0] == 'V' && tag[1] == 'B' && tag[2] == 'R' && tag[3] == 'I' {
			numFrames := binary.BigEndian.Uint32(frame[off+14 : off+18])
			if numFrames > 0 {
				return numFrames, true, true
			}
			return 0, false, true
		}
	}

	return 0, false, false
}

// getMP3Duration 纯标准库解析 MP3 文件时长（支持 ID3v2 跳过、MPEG 1/2/2.5 Layer I/II/III、
// Xing/Info/VBRI VBR 头与 CBR/VBR 逐帧累加），施加字节数、帧数与 ctx 取消上限防 DoS 与伪造头绕过。
func getMP3Duration(ctx context.Context, r io.Reader) (float64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}

	var totalSize int64 = -1
	if rs, ok := r.(io.ReadSeeker); ok {
		if sz, err := rs.Seek(0, io.SeekEnd); err == nil {
			totalSize = sz
		}
		if _, err := rs.Seek(0, io.SeekStart); err != nil {
			return 0, fmt.Errorf("failed to seek mp3 file: %w", err)
		}
	}

	sr := newAudioSlidingReader(r, 32*1024, maxMP3ReadBytes)

	// 1. Skip optional leading ID3v2 tag(s).
	for range maxMP3ID3Tags {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if err := sr.ensure(10); err != nil {
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("mp3 read limit exceeded")
			}
			if err != io.EOF {
				return 0, fmt.Errorf("failed to read mp3 header: %w", err)
			}
			break
		}
		tagLen, ok := parseID3v2Header(sr.bytes()[:10])
		if !ok {
			break
		}
		sr.consume(10)
		if err := sr.discard(ctx, tagLen); err != nil {
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("mp3 read limit exceeded")
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return 0, err
			}
			return 0, errors.New("truncated mp3 id3v2 tag")
		}
	}

	// 2. Locate and confirm the first valid MPEG audio frame.
	var (
		locked           bool
		lockedVersion    int
		lockedLayer      int
		lockedSampleRate int
		frames           int
		totalSamples     uint64
		minDuration      float64
		scanSteps        int
	)

	for !locked {
		if scanSteps&255 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		scanSteps++

		if err := sr.ensure(4); err != nil {
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("mp3 read limit exceeded")
			}
			if err == io.EOF {
				break
			}
			return 0, fmt.Errorf("failed to read mp3 stream: %w", err)
		}

		buf := sr.bytes()
		idx := bytes.IndexByte(buf, 0xFF)
		if idx < 0 {
			sr.consume(len(buf))
			continue
		}
		if idx > 0 {
			sr.consume(idx)
			continue
		}

		h1, ok := parseMP3FrameHeader(buf[:4])
		if !ok {
			sr.consume(1)
			continue
		}

		if err := sr.ensure(h1.frameSize); err != nil {
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("mp3 read limit exceeded")
			}
			if err == io.EOF {
				// Current candidate cannot form a complete frame; check if a smaller valid frame starts later.
				sr.consume(1)
				continue
			}
			return 0, fmt.Errorf("failed to read mp3 frame: %w", err)
		}

		frame1 := sr.bytes()[:h1.frameSize]
		if vbrFrames, hasVBRCount, isVBRFrame := parseMP3VBRHeader(frame1, h1); isVBRFrame {
			if hasVBRCount {
				xingDuration := float64(vbrFrames) * float64(h1.samplesPerFrame) / float64(h1.sampleRate)
				plausible := true
				if totalSize >= 0 {
					remainingAfterFirst := totalSize - (sr.pos + int64(h1.frameSize))
					if remainingAfterFirst > 65536 {
						maxFrameBytes := int64(mp3MaxFrameSize(h1.version, h1.layer, h1.sampleRate))
						if maxFrameBytes > 0 && (remainingAfterFirst-65536)/maxFrameBytes > int64(vbrFrames) {
							plausible = false
						}
					}
				}
				if plausible {
					return xingDuration, nil
				}
				// Forged/inconsistent tiny VBR frame count: keep xingDuration as lower bound and walk frames.
				minDuration = xingDuration
			}
			locked = true
			lockedVersion = h1.version
			lockedLayer = h1.layer
			lockedSampleRate = h1.sampleRate
			sr.consume(h1.frameSize)
			break
		}

		// Confirm frame1 by checking the immediately following frame header (or exact EOF / ID3v1).
		err := sr.ensure(h1.frameSize + 4)
		if errors.Is(err, errAudioReadLimitExceeded) {
			return 0, errors.New("mp3 read limit exceeded")
		}
		if err != nil && err != io.EOF {
			return 0, fmt.Errorf("failed to read mp3 stream: %w", err)
		}

		if sr.available() >= h1.frameSize+4 {
			next4 := sr.bytes()[h1.frameSize : h1.frameSize+4]
			if h2, ok2 := parseMP3FrameHeader(next4); ok2 &&
				h2.version == h1.version && h2.layer == h1.layer && h2.sampleRate == h1.sampleRate {
				locked = true
				lockedVersion = h1.version
				lockedLayer = h1.layer
				lockedSampleRate = h1.sampleRate
				frames = 1
				totalSamples = uint64(h1.samplesPerFrame)
				sr.consume(h1.frameSize)
				break
			}
			if next4[0] == 'T' && next4[1] == 'A' && next4[2] == 'G' {
				// Accept a single-frame MP3 immediately followed by a 128-byte ID3v1 tag at EOF.
				if tagErr := sr.ensure(h1.frameSize + 129); errors.Is(tagErr, errAudioReadLimitExceeded) {
					return 0, errors.New("mp3 read limit exceeded")
				}
				if sr.eof && sr.available() == h1.frameSize+128 {
					return float64(h1.samplesPerFrame) / float64(h1.sampleRate), nil
				}
			}
			sr.consume(1)
			continue
		}

		// Reached EOF within < 4 bytes after frame1: accept genuine single-frame MP3 ending at EOF.
		rem := sr.available() - h1.frameSize
		validTail := rem == 0
		if !validTail && rem > 0 && rem <= 3 {
			validTail = true
			tail := sr.bytes()[h1.frameSize:sr.available()]
			for _, b := range tail {
				if b != 0 {
					validTail = false
					break
				}
			}
		}
		if validTail {
			return float64(h1.samplesPerFrame) / float64(h1.sampleRate), nil
		}
		sr.consume(1)
	}

	if !locked {
		return 0, errors.New("no valid mp3 frames found")
	}

	// 3. Walk all remaining frames matching the locked MPEG stream parameters.
	resyncSteps := 0
	for {
		if frames&255 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		if err := sr.ensure(4); err != nil {
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("mp3 read limit exceeded")
			}
			if err == io.EOF {
				break
			}
			return 0, fmt.Errorf("failed to read mp3 frame: %w", err)
		}

		b4 := sr.bytes()[:4]
		if h, ok := parseMP3FrameHeader(b4); ok &&
			h.version == lockedVersion && h.layer == lockedLayer && h.sampleRate == lockedSampleRate {
			if frames >= maxMP3Frames {
				return 0, errors.New("mp3 frame limit exceeded")
			}
			if err := sr.ensure(h.frameSize); err != nil {
				if errors.Is(err, errAudioReadLimitExceeded) {
					return 0, errors.New("mp3 read limit exceeded")
				}
				if err == io.EOF {
					break
				}
				return 0, fmt.Errorf("failed to read mp3 frame: %w", err)
			}
			frames++
			totalSamples += uint64(h.samplesPerFrame)
			sr.consume(h.frameSize)
			continue
		}

		// Trailing ID3v1 / APEv2 tags mark clean end of audio frames.
		if b4[0] == 'T' && b4[1] == 'A' && b4[2] == 'G' {
			break
		}
		if b4[0] == 'A' && b4[1] == 'P' && b4[2] == 'E' && b4[3] == 'T' {
			if err := sr.ensure(8); err == nil && bytes.Equal(sr.bytes()[:8], []byte("APETAGEX")) {
				break
			}
		}
		// Skip embedded ID3v2 tag if valid.
		if b4[0] == 'I' && b4[1] == 'D' && b4[2] == '3' {
			if err := sr.ensure(10); err == nil {
				if tagLen, ok := parseID3v2Header(sr.bytes()[:10]); ok {
					sr.consume(10)
					if derr := sr.discard(ctx, tagLen); derr != nil {
						if errors.Is(derr, errAudioReadLimitExceeded) {
							return 0, errors.New("mp3 read limit exceeded")
						}
						if errors.Is(derr, context.Canceled) || errors.Is(derr, context.DeadlineExceeded) {
							return 0, derr
						}
						break
					}
					continue
				}
			}
		}

		// Resync forward, requiring two consecutive matching frames (or exact EOF) to re-lock.
		sr.consume(1)
		resynced := false
		for {
			if resyncSteps&255 == 0 {
				if err := ctx.Err(); err != nil {
					return 0, err
				}
			}
			resyncSteps++

			if err := sr.ensure(4); err != nil {
				if errors.Is(err, errAudioReadLimitExceeded) {
					return 0, errors.New("mp3 read limit exceeded")
				}
				if err == io.EOF {
					break
				}
				return 0, fmt.Errorf("failed to read mp3 stream: %w", err)
			}
			buf := sr.bytes()
			if buf[0] == 'T' && buf[1] == 'A' && buf[2] == 'G' {
				break
			}
			if buf[0] == 'A' && buf[1] == 'P' && buf[2] == 'E' && buf[3] == 'T' {
				if err := sr.ensure(8); err == nil && bytes.Equal(sr.bytes()[:8], []byte("APETAGEX")) {
					break
				}
			}
			idx := bytes.IndexByte(buf, 0xFF)
			if idx < 0 {
				sr.consume(len(buf))
				continue
			}
			if idx > 0 {
				sr.consume(idx)
				continue
			}
			hA, okA := parseMP3FrameHeader(buf[:4])
			if !okA || hA.version != lockedVersion || hA.layer != lockedLayer || hA.sampleRate != lockedSampleRate {
				sr.consume(1)
				continue
			}
			err := sr.ensure(hA.frameSize + 4)
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("mp3 read limit exceeded")
			}
			if err != nil && err != io.EOF {
				return 0, fmt.Errorf("failed to read mp3 stream: %w", err)
			}
			if sr.available() >= hA.frameSize+4 {
				next4 := sr.bytes()[hA.frameSize : hA.frameSize+4]
				if hB, okB := parseMP3FrameHeader(next4); okB &&
					hB.version == lockedVersion && hB.layer == lockedLayer && hB.sampleRate == lockedSampleRate {
					resynced = true
					break
				}
				sr.consume(1)
				continue
			}
			if sr.available() == hA.frameSize {
				resynced = true
				break
			}
			sr.consume(1)
		}
		if !resynced {
			break
		}
	}

	duration := float64(totalSamples) / float64(lockedSampleRate)
	if minDuration > duration {
		duration = minDuration
	}
	if duration <= 0 {
		return 0, errors.New("no valid mp3 frames found")
	}
	return duration, nil
}

// hasValidTrailingRIFFChunks reports whether [dataStart+pcmSize, endPos) consists solely
// of well-formed RIFF subchunks (e.g. LIST/INFO/id3). When a WAV file spoofs a
// tiny data chunk size in front of real PCM audio, the remaining bytes will not
// parse as valid RIFF chunks summing to endPos.
func hasValidTrailingRIFFChunks(r io.ReadSeeker, dataStart, pcmSize, endPos int64) bool {
	pos := dataStart + pcmSize
	if pcmSize%2 == 1 && pos < endPos {
		pos++
	}
	if pos >= endPos {
		return true
	}
	var hdr [8]byte
	for chunks := 0; pos < endPos; chunks++ {
		if chunks >= maxRIFFChunks || endPos-pos < 8 {
			return false
		}
		if _, err := r.Seek(pos, io.SeekStart); err != nil {
			return false
		}
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return false
		}
		for i := 0; i < 4; i++ {
			if hdr[i] < 0x20 || hdr[i] > 0x7e {
				return false
			}
		}
		chunkSize := int64(binary.LittleEndian.Uint32(hdr[4:8]))
		next := pos + 8 + chunkSize
		if next > endPos {
			return false
		}
		if chunkSize%2 == 1 && next < endPos {
			next++
		}
		if next <= pos {
			return false
		}
		pos = next
	}
	return pos == endPos
}

// getWAVDuration 纯标准库解析 WAV (RIFF....WAVE) 的 fmt 与 data chunk 获取精确时长，
// 兼容 chunk 偶字节对齐、WAVEFORMATEXTENSIBLE 扩展头、流式 WAV（data size=0/0xFFFFFFFF）
// 并防御伪造极小 data chunk size 或虚高 ByteRate 规避计费。
func getWAVDuration(r io.ReadSeeker) (float64, error) {
	fileSize, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, fmt.Errorf("failed to seek wav file: %w", err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek wav file: %w", err)
	}
	if fileSize < 12 {
		return 0, errors.New("invalid wav file")
	}

	var riffHdr [12]byte
	if _, err := io.ReadFull(r, riffHdr[:]); err != nil {
		return 0, errors.New("invalid wav file")
	}
	if string(riffHdr[0:4]) != "RIFF" || string(riffHdr[8:12]) != "WAVE" {
		return 0, errors.New("invalid wav file")
	}

	var (
		hasFmt           bool
		audioFormat      uint16
		subFormat        uint16
		numChannels      uint16
		sampleRate       uint32
		byteRate         uint32
		blockAlign       uint16
		bitsPerSample    uint16
		hasData          bool
		dataStart        int64
		declaredDataSize int64
		factSamples      uint32
	)

	var chunkHdr [8]byte
	var fmtBuf [40]byte
	pos := int64(12)
	for chunks := 0; pos+8 <= fileSize; chunks++ {
		if chunks >= maxRIFFChunks {
			return 0, errors.New("wav chunk limit exceeded")
		}
		if _, err := r.Seek(pos, io.SeekStart); err != nil {
			return 0, fmt.Errorf("failed to seek wav chunk: %w", err)
		}
		if _, err := io.ReadFull(r, chunkHdr[:]); err != nil {
			break
		}
		chunkID := string(chunkHdr[0:4])
		chunkSize := int64(binary.LittleEndian.Uint32(chunkHdr[4:8]))
		payloadStart := pos + 8
		avail := fileSize - payloadStart

		switch chunkID {
		case "fmt ":
			if chunkSize < 16 || avail < 16 {
				return 0, errors.New("invalid wav fmt chunk")
			}
			readLen := chunkSize
			if readLen > avail {
				readLen = avail
			}
			if readLen > int64(len(fmtBuf)) {
				readLen = int64(len(fmtBuf))
			}
			if _, err := io.ReadFull(r, fmtBuf[:readLen]); err != nil {
				return 0, errors.New("invalid wav fmt chunk")
			}
			audioFormat = binary.LittleEndian.Uint16(fmtBuf[0:2])
			numChannels = binary.LittleEndian.Uint16(fmtBuf[2:4])
			sampleRate = binary.LittleEndian.Uint32(fmtBuf[4:8])
			byteRate = binary.LittleEndian.Uint32(fmtBuf[8:12])
			blockAlign = binary.LittleEndian.Uint16(fmtBuf[12:14])
			bitsPerSample = binary.LittleEndian.Uint16(fmtBuf[14:16])
			if audioFormat == 0xFFFE && readLen >= 40 {
				cbSize := binary.LittleEndian.Uint16(fmtBuf[16:18])
				if cbSize >= 22 {
					subFormat = binary.LittleEndian.Uint16(fmtBuf[24:26])
				}
			}
			hasFmt = true
		case "fact":
			if chunkSize >= 4 && avail >= 4 {
				var factBuf [4]byte
				if _, err := io.ReadFull(r, factBuf[:]); err == nil {
					factSamples = binary.LittleEndian.Uint32(factBuf[:])
				}
			}
		case "data":
			if !hasData {
				hasData = true
				dataStart = payloadStart
				declaredDataSize = chunkSize
			}
			if hasFmt {
				pos = fileSize // Both fmt and data found; exit chunk scan.
				continue
			}
		}

		if chunkSize > avail {
			break
		}
		padded := chunkSize + (chunkSize & 1)
		nextPos := payloadStart + padded
		if nextPos <= pos || nextPos > fileSize {
			break
		}
		pos = nextPos
	}

	if !hasFmt {
		return 0, errors.New("invalid wav file")
	}
	if !hasData {
		return 0, errors.New("failed to find PCM data chunk")
	}

	actualPCM := fileSize - dataStart
	if actualPCM <= 0 {
		return 0, errors.New("invalid wav header metadata")
	}

	pcmSize := declaredDataSize
	// 流式 WAV（size=0 或 0xFFFFFFFF 等大于实际剩余长度）或伪造极小 data chunk size 规避计费时，
	// 统一按实际音频载荷长度计算时长；合法尾随 RIFF 子块（LIST/INFO/id3 等）仍按声明值排除。
	if pcmSize <= 0 || pcmSize > actualPCM {
		pcmSize = actualPCM
	} else if actualPCM > pcmSize && !hasValidTrailingRIFFChunks(r, dataStart, pcmSize, fileSize) {
		pcmSize = actualPCM
	}

	effectiveFormat := audioFormat
	if audioFormat == 0xFFFE && subFormat != 0 {
		effectiveFormat = subFormat
	}

	var effectiveByteRate float64
	isUncompressed := effectiveFormat == 1 || effectiveFormat == 3 || effectiveFormat == 6 || effectiveFormat == 7
	if isUncompressed {
		if sampleRate == 0 || numChannels == 0 || bitsPerSample < 8 {
			return 0, errors.New("invalid wav header metadata")
		}
		bytesPerSample := uint64((bitsPerSample + 7) / 8)
		minBytesPerFrame := uint64(numChannels) * bytesPerSample
		expectedByteRate := minBytesPerFrame * uint64(sampleRate)
		if expectedByteRate == 0 {
			return 0, errors.New("invalid byte depth calculation")
		}
		// Allow container-aligned PCM (e.g. 24-bit in 32-bit slots) when blockAlign and byteRate are consistent,
		// while rejecting inflated byteRate spoofing.
		if uint64(blockAlign) >= minBytesPerFrame &&
			uint64(blockAlign) <= uint64(numChannels)*8 &&
			uint64(blockAlign)*uint64(sampleRate) == uint64(byteRate) {
			effectiveByteRate = float64(byteRate)
		} else {
			effectiveByteRate = float64(expectedByteRate)
		}
	} else {
		if sampleRate == 0 || numChannels == 0 || byteRate == 0 {
			return 0, errors.New("invalid wav header metadata")
		}
		effectiveByteRate = float64(byteRate)
	}

	durationSeconds := float64(pcmSize) / effectiveByteRate
	if !isUncompressed && factSamples > 0 && sampleRate > 0 {
		if factSec := float64(factSamples) / float64(sampleRate); factSec > durationSeconds {
			durationSeconds = factSec
		}
	}
	if math.IsNaN(durationSeconds) || math.IsInf(durationSeconds, 0) || durationSeconds <= 0 {
		return 0, errors.New("invalid wav duration")
	}
	return durationSeconds, nil
}

// flacCRC8 computes the FLAC frame header CRC-8 (polynomial 0x07, MSB-first).
func flacCRC8(data []byte) byte {
	var crc byte
	for _, b := range data {
		crc ^= b
		for range 8 {
			if crc&0x80 != 0 {
				crc = (crc << 1) ^ 0x07
			} else {
				crc <<= 1
			}
		}
	}
	return crc
}

// decodeFLACUTF8 decodes a FLAC UTF-8 coded frame/sample number (RFC 9639 §9.1.5).
func decodeFLACUTF8(b []byte, allow36Bit bool) (uint64, int, bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	first := b[0]
	if first < 0x80 {
		return uint64(first), 1, true
	}
	var length int
	var mask byte
	switch {
	case first&0xE0 == 0xC0:
		length, mask = 2, 0x1F
	case first&0xF0 == 0xE0:
		length, mask = 3, 0x0F
	case first&0xF8 == 0xF0:
		length, mask = 4, 0x07
	case first&0xFC == 0xF8:
		length, mask = 5, 0x03
	case first&0xFE == 0xFC:
		length, mask = 6, 0x01
	case first == 0xFE && allow36Bit:
		length, mask = 7, 0x00
	default:
		return 0, 0, false
	}
	if len(b) < length {
		return 0, 0, false
	}
	val := uint64(first & mask)
	for i := 1; i < length; i++ {
		if b[i]&0xC0 != 0x80 {
			return 0, 0, false
		}
		val = (val << 6) | uint64(b[i]&0x3F)
	}
	return val, length, true
}

type flacFrameHeader struct {
	variableBlockSize bool
	blockSize         int
	number            uint64
	headerLen         int
}

var flacSampleRatesByCode = [16]uint32{
	0, 88200, 176400, 192000,
	8000, 16000, 22050, 24000,
	32000, 44100, 48000, 96000,
	0, 0, 0, 0,
}

var flacBitsPerSampleByCode = [8]int{0, 8, 12, 0, 16, 20, 24, 32}

// parseFLACFrameHeader validates an RFC 9639 FLAC frame header (sync, parameters matching
// STREAMINFO, UTF-8 coded frame/sample number, and CRC-8) without decoding audio subframes.
func parseFLACFrameHeader(b []byte, streamSampleRate uint32, streamChannels, streamBitsPerSample int) (flacFrameHeader, bool) {
	if len(b) < 6 {
		return flacFrameHeader{}, false
	}
	// 14-bit sync code (0xFFF8..0xFFF9) + 1-bit reserved (0) + 1-bit blocking strategy.
	if b[0] != 0xFF || (b[1]&0xFE) != 0xF8 {
		return flacFrameHeader{}, false
	}
	variableBlockSize := (b[1] & 0x01) != 0

	bsCode := b[2] >> 4
	srCode := b[2] & 0x0F
	chCode := b[3] >> 4
	bpsCode := (b[3] >> 1) & 0x07
	if b[3]&0x01 != 0 { // reserved bit must be 0
		return flacFrameHeader{}, false
	}
	if bsCode == 0 || srCode == 15 || chCode > 10 || bpsCode == 3 {
		return flacFrameHeader{}, false
	}

	var channels int
	if chCode <= 7 {
		channels = int(chCode) + 1
	} else {
		channels = 2 // left/side, right/side, mid/side stereo
	}
	if channels != streamChannels {
		return flacFrameHeader{}, false
	}

	bps := flacBitsPerSampleByCode[bpsCode]
	if bps == 0 {
		bps = streamBitsPerSample
	}
	if bps != streamBitsPerSample {
		return flacFrameHeader{}, false
	}

	number, nLen, ok := decodeFLACUTF8(b[4:], variableBlockSize)
	if !ok {
		return flacFrameHeader{}, false
	}
	idx := 4 + nLen

	var blockSize int
	switch {
	case bsCode == 1:
		blockSize = 192
	case bsCode >= 2 && bsCode <= 5:
		blockSize = 576 << (bsCode - 2)
	case bsCode == 6:
		if idx+1 > len(b) {
			return flacFrameHeader{}, false
		}
		blockSize = int(b[idx]) + 1
		idx++
	case bsCode == 7:
		if idx+2 > len(b) {
			return flacFrameHeader{}, false
		}
		blockSize = int(binary.BigEndian.Uint16(b[idx:idx+2])) + 1
		idx += 2
	default: // 8..15
		blockSize = 256 << (bsCode - 8)
	}

	var sr uint32
	switch srCode {
	case 0:
		sr = streamSampleRate
	case 12:
		if idx+1 > len(b) {
			return flacFrameHeader{}, false
		}
		sr = uint32(b[idx]) * 1000
		idx++
	case 13:
		if idx+2 > len(b) {
			return flacFrameHeader{}, false
		}
		sr = uint32(binary.BigEndian.Uint16(b[idx : idx+2]))
		idx += 2
	case 14:
		if idx+2 > len(b) {
			return flacFrameHeader{}, false
		}
		sr = uint32(binary.BigEndian.Uint16(b[idx:idx+2])) * 10
		idx += 2
	default:
		sr = flacSampleRatesByCode[srCode]
	}
	if sr == 0 || sr != streamSampleRate {
		return flacFrameHeader{}, false
	}

	if idx+1 > len(b) {
		return flacFrameHeader{}, false
	}
	if flacCRC8(b[:idx]) != b[idx] {
		return flacFrameHeader{}, false
	}

	return flacFrameHeader{
		variableBlockSize: variableBlockSize,
		blockSize:         blockSize,
		number:            number,
		headerLen:         idx + 1,
	}, true
}

// getFLACDuration 纯标准库解析 FLAC 文件的 STREAMINFO（type 0，34 字节：20-bit sampleRate +
// 36-bit totalSamples）并扫描音频帧头校验实际采样数，防止 NSamples=0 或伪造极小采样数规避计费。
func getFLACDuration(ctx context.Context, r io.ReadSeeker) (float64, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek flac file: %w", err)
	}

	sr := newAudioSlidingReader(r, 32*1024, maxFLACReadBytes)

	// 1. Validate 4-byte "fLaC" stream marker.
	if err := sr.ensure(4); err != nil {
		return 0, errors.New("invalid flac stream: missing fLaC magic")
	}
	if !bytes.Equal(sr.bytes()[:4], []byte("fLaC")) {
		return 0, errors.New("invalid flac stream: missing fLaC magic")
	}
	sr.consume(4)

	// 2. First metadata block MUST be STREAMINFO (type 0, length 34 bytes).
	if err := sr.ensure(4); err != nil {
		return 0, errors.New("invalid flac stream: truncated metadata header")
	}
	metaHdr := sr.bytes()[:4]
	isLast := (metaHdr[0] & 0x80) != 0
	blockType := metaHdr[0] & 0x7F
	blockLen := int64(metaHdr[1])<<16 | int64(metaHdr[2])<<8 | int64(metaHdr[3])
	if blockType != 0 || blockLen != 34 {
		return 0, errors.New("invalid flac stream info")
	}
	sr.consume(4)

	if err := sr.ensure(34); err != nil {
		return 0, errors.New("invalid flac stream info: truncated STREAMINFO")
	}
	info := sr.bytes()[:34]
	sampleRate := (uint32(info[10]) << 12) | (uint32(info[11]) << 4) | (uint32(info[12]) >> 4)
	channels := int((info[12]>>1)&0x07) + 1
	bitsPerSample := int(((info[12]&0x01)<<4)|(info[13]>>4)) + 1
	totalSamples := (uint64(info[13]&0x0F) << 32) |
		(uint64(info[14]) << 24) |
		(uint64(info[15]) << 16) |
		(uint64(info[16]) << 8) |
		uint64(info[17])
	sr.consume(34)

	if sampleRate == 0 || channels < 1 || channels > 8 || bitsPerSample < 4 || bitsPerSample > 32 {
		return 0, errors.New("invalid flac stream info")
	}

	// 3. Skip remaining metadata blocks with block-count, byte-cap, and ctx checks.
	metaBlocks := 1
	for !isLast {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		if metaBlocks >= maxFLACMetadataBlocks {
			return 0, errors.New("flac metadata block limit exceeded")
		}
		if err := sr.ensure(4); err != nil {
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("flac read limit exceeded")
			}
			return 0, errors.New("truncated flac metadata block")
		}
		mh := sr.bytes()[:4]
		isLast = (mh[0] & 0x80) != 0
		blockType = mh[0] & 0x7F
		blockLen = int64(mh[1])<<16 | int64(mh[2])<<8 | int64(mh[3])
		if blockType == 127 {
			return 0, errors.New("invalid flac metadata block type")
		}
		sr.consume(4)
		if err := sr.discard(ctx, blockLen); err != nil {
			if errors.Is(err, errAudioReadLimitExceeded) {
				return 0, errors.New("flac read limit exceeded")
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return 0, err
			}
			return 0, errors.New("truncated flac metadata block")
		}
		metaBlocks++
	}

	// 4. Scan FLAC audio frame headers (sync + CRC-8 + monotonic frame/sample sequence)
	// to support totalSamples=0 streams and defeat forged tiny STREAMINFO.totalSamples.
	var countedSamples uint64
	if err := sr.ensure(16); err == nil || (err == io.EOF && sr.available() >= 6) {
		h0, ok0 := parseFLACFrameHeader(sr.bytes(), sampleRate, channels, bitsPerSample)
		if !ok0 || h0.number != 0 {
			if totalSamples == 0 {
				return 0, errors.New("failed to decode flac frames: invalid initial frame header")
			}
		} else {
			frames := 1
			variableBlockSize := h0.variableBlockSize
			countedSamples = uint64(h0.blockSize)
			var nextNum uint64 = 1
			if variableBlockSize {
				nextNum = uint64(h0.blockSize)
			}
			syncSecondByte := byte(0xF8)
			if variableBlockSize {
				syncSecondByte = 0xF9
			}
			skip := h0.headerLen + 2
			if skip > sr.available() {
				skip = sr.available()
			}
			sr.consume(skip)

			scanSteps := 0
			for {
				if scanSteps&255 == 0 {
					if err := ctx.Err(); err != nil {
						return 0, err
					}
				}
				scanSteps++

				err := sr.ensure(16)
				if errors.Is(err, errAudioReadLimitExceeded) {
					if totalSamples == 0 {
						return 0, errors.New("flac read limit exceeded")
					}
					break
				}
				if err != nil && err != io.EOF {
					return 0, fmt.Errorf("failed to read flac stream: %w", err)
				}
				if sr.available() < 6 {
					break
				}

				buf := sr.bytes()
				idx := bytes.IndexByte(buf, 0xFF)
				if idx < 0 {
					sr.consume(len(buf))
					continue
				}
				if idx > 0 {
					sr.consume(idx)
					continue
				}
				if len(buf) < 16 && !sr.eof {
					continue
				}
				if buf[1] != syncSecondByte {
					sr.consume(1)
					continue
				}
				h, ok := parseFLACFrameHeader(buf, sampleRate, channels, bitsPerSample)
				if !ok || h.variableBlockSize != variableBlockSize || h.number != nextNum {
					sr.consume(1)
					continue
				}
				if frames >= maxFLACFrames {
					return 0, errors.New("flac frame limit exceeded")
				}
				frames++
				if !variableBlockSize {
					countedSamples += uint64(h.blockSize)
					nextNum++
				} else {
					countedSamples = h.number + uint64(h.blockSize)
					nextNum = countedSamples
				}
				skip := h.headerLen + 2
				if skip > sr.available() {
					skip = sr.available()
				}
				sr.consume(skip)
			}
		}
	} else if errors.Is(err, errAudioReadLimitExceeded) && totalSamples == 0 {
		return 0, errors.New("flac read limit exceeded")
	} else if err != nil && err != io.EOF {
		return 0, fmt.Errorf("failed to read flac stream: %w", err)
	}

	if countedSamples > totalSamples {
		totalSamples = countedSamples
	}
	if totalSamples == 0 {
		return 0, errors.New("flac stream contains no audio samples")
	}

	duration := float64(totalSamples) / float64(sampleRate)
	return duration, nil
}

// checkM4ASampleBudget refuses a file whose stts tables declare more samples than maxM4ASamples
// in total. It reads only the tables (eight bytes per entry, so bounded by the file size) and
// adds the declared counts with a 64-bit total, never creating a per-sample object.
func checkM4ASampleBudget(r io.ReadSeeker) error {
	boxes, err := mp4.ExtractBoxWithPayload(r, nil, mp4.BoxPath{
		mp4.BoxTypeMoov(), mp4.BoxTypeTrak(), mp4.BoxTypeMdia(), mp4.BoxTypeMinf(), mp4.BoxTypeStbl(), mp4.BoxTypeStts(),
	})
	if err != nil {
		return fmt.Errorf("failed to read m4a/mp4 sample table: %w", err)
	}
	var declared uint64
	for _, box := range boxes {
		stts, ok := box.Payload.(*mp4.Stts)
		if !ok {
			continue
		}
		for _, entry := range stts.Entries {
			declared += uint64(entry.SampleCount)
			if declared > maxM4ASamples {
				return errM4ASampleBudgetExceeded
			}
		}
	}
	return nil
}

// getM4ADuration 解析 M4A/MP4 文件的 'mvhd'、轨道 'mdhd' 与样本表以防伪造零时长。
func getM4ADuration(r io.ReadSeeker) (float64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek m4a/mp4 file: %w", err)
	}
	if err := checkM4ASampleBudget(r); err != nil {
		return 0, err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek m4a/mp4 file: %w", err)
	}
	info, err := mp4.Probe(r)
	if err != nil {
		return 0, fmt.Errorf("failed to probe m4a/mp4 file: %w", err)
	}
	var bestDuration float64
	if info.Timescale > 0 && info.Duration > 0 {
		bestDuration = float64(info.Duration) / float64(info.Timescale)
	}
	for _, track := range info.Tracks {
		if track == nil || track.Timescale == 0 {
			continue
		}
		if track.Duration > 0 {
			if td := float64(track.Duration) / float64(track.Timescale); td > bestDuration {
				bestDuration = td
			}
		}
		if len(track.Samples) > 0 {
			var sampleTicks uint64
			for _, s := range track.Samples {
				sampleTicks += uint64(s.TimeDelta)
			}
			if sampleTicks > 0 {
				if sd := float64(sampleTicks) / float64(track.Timescale); sd > bestDuration {
					bestDuration = sd
				}
			}
		}
	}
	if math.IsNaN(bestDuration) || math.IsInf(bestDuration, 0) || bestDuration <= 0 {
		return 0, errors.New("invalid m4a/mp4 duration")
	}
	return bestDuration, nil
}

// getOGGDuration parses Ogg Vorbis page headers (identification header +
// per-logical-bitstream granule positions) without decoding PCM samples,
// preventing CPU DoS from highly compressible silent Vorbis payloads.
func getOGGDuration(r io.ReadSeeker) (float64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek ogg file: %w", err)
	}

	type vorbisStreamState struct {
		sampleRate int64
		maxGranule int64
		isVorbis   bool
	}
	activeStreams := make(map[uint32]*vorbisStreamState)
	var totalDuration float64
	foundVorbis := false
	var hdr [27]byte
	var segBuf [255]byte
	var scannedBytes int64
	pages := 0

	for {
		if pages >= maxOggVorbisPages || scannedBytes > maxOpusSyncScanBytes {
			return 0, errors.New("ogg vorbis scan limit exceeded")
		}
		_, err := io.ReadFull(r, hdr[:])
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("failed to read ogg page: %w", err)
		}
		scannedBytes += int64(len(hdr))
		if !bytes.Equal(hdr[0:4], oggPageMagic) {
			return 0, errors.New("not a valid ogg vorbis stream")
		}
		pages++

		headerType := hdr[5]
		granulePos := int64(binary.LittleEndian.Uint64(hdr[6:14]))
		serial := binary.LittleEndian.Uint32(hdr[14:18])
		numSegments := int(hdr[26])
		if numSegments > 0 {
			if _, err := io.ReadFull(r, segBuf[:numSegments]); err != nil {
				break
			}
			scannedBytes += int64(numSegments)
		}
		var pageSize int64
		for i := range numSegments {
			pageSize += int64(segBuf[i])
		}
		scannedBytes += pageSize

		stream := activeStreams[serial]
		if headerType&0x02 != 0 {
			if stream != nil && stream.isVorbis && stream.sampleRate > 0 && stream.maxGranule > 0 {
				totalDuration += float64(stream.maxGranule) / float64(stream.sampleRate)
			}
			stream = &vorbisStreamState{}
			activeStreams[serial] = stream
			// Vorbis identification header is 30 bytes on the BOS page:
			// [0:7] = "\x01vorbis", [7:11] = version(0), [11] = channels, [12:16] = sampleRate.
			if pageSize >= 30 {
				var ident [30]byte
				if _, err := io.ReadFull(r, ident[:]); err != nil {
					break
				}
				if pageSize > 30 {
					if _, err := r.Seek(pageSize-30, io.SeekCurrent); err != nil {
						break
					}
				}
				if bytes.Equal(ident[0:7], vorbisIdentHead) {
					version := binary.LittleEndian.Uint32(ident[7:11])
					channels := ident[11]
					sampleRate := int64(binary.LittleEndian.Uint32(ident[12:16]))
					if version == 0 && channels > 0 && sampleRate > 0 {
						stream.isVorbis = true
						stream.sampleRate = sampleRate
						foundVorbis = true
					}
				}
			} else if pageSize > 0 {
				if _, err := r.Seek(pageSize, io.SeekCurrent); err != nil {
					break
				}
			}
		} else {
			if stream == nil {
				stream = &vorbisStreamState{}
				activeStreams[serial] = stream
			}
			if pageSize > 0 {
				if _, err := r.Seek(pageSize, io.SeekCurrent); err != nil {
					break
				}
			}
		}

		if stream.isVorbis && granulePos > stream.maxGranule {
			stream.maxGranule = granulePos
		}
		if headerType&0x04 != 0 {
			if stream.isVorbis && stream.sampleRate > 0 && stream.maxGranule > 0 {
				totalDuration += float64(stream.maxGranule) / float64(stream.sampleRate)
			}
			delete(activeStreams, serial)
		}
	}

	for _, stream := range activeStreams {
		if stream.isVorbis && stream.sampleRate > 0 && stream.maxGranule > 0 {
			totalDuration += float64(stream.maxGranule) / float64(stream.sampleRate)
		}
	}
	if !foundVorbis || totalDuration <= 0 {
		return 0, errors.New("ogg vorbis stream contains no audio samples")
	}
	return totalDuration, nil
}

// opusFrameSamplesByConfig maps RFC 6716 Section 3.1 TOC config (0..31) to
// samples per frame at 48000 Hz.
var opusFrameSamplesByConfig = [32]int64{
	480, 960, 1920, 2880, // 0..3: SILK NB 10/20/40/60ms
	480, 960, 1920, 2880, // 4..7: SILK MB
	480, 960, 1920, 2880, // 8..11: SILK WB
	480, 960, // 12..13: Hybrid SWB 10/20ms
	480, 960, // 14..15: Hybrid FB 10/20ms
	120, 240, 480, 960, // 16..19: CELT NB 2.5/5/10/20ms
	120, 240, 480, 960, // 20..23: CELT WB
	120, 240, 480, 960, // 24..27: CELT SWB
	120, 240, 480, 960, // 28..31: CELT FB
}

func opusPacketSamples(pktHeader []byte) int64 {
	if len(pktHeader) == 0 {
		return 0
	}
	if len(pktHeader) >= 8 {
		tag := string(pktHeader[:8])
		if tag == "OpusHead" || tag == "OpusTags" {
			return 0
		}
	}
	toc := pktHeader[0]
	frameSamples := opusFrameSamplesByConfig[toc>>3]
	var frameCount int64
	switch toc & 0x03 {
	case 0:
		frameCount = 1
	case 1, 2:
		frameCount = 2
	case 3:
		if len(pktHeader) < 2 {
			return 0
		}
		frameCount = int64(pktHeader[1] & 0x3f)
		if frameCount == 0 {
			return 0
		}
	}
	return frameSamples * frameCount
}

// getOpusDuration 解析 Opus 文件（在 OGG 容器中）以获取时长。
// R14-010: 同时按逻辑流（BOS/serial）累加链式 Ogg granule position，并按 RFC 6716 TOC
// 字节统计实际音频帧时长，取较大值以防止链式 Ogg 或负 granule 伪造规避 STT 计费。
func getOpusDuration(ctx context.Context, r io.ReadSeeker) (float64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek opus file: %w", err)
	}

	type oggStreamState struct {
		maxGranule int64
		inPacket   bool
		hdr        [8]byte
		hdrLen     int
	}
	activeStreams := make(map[uint32]*oggStreamState)
	var finishedGranuleSamples int64
	var totalPacketSamples int64
	foundPage := false
	var buf [27]byte     // OGG 页面头部最小大小
	var segBuf [255]byte // 复用固定栈缓冲避免每页堆分配
	var pageBuf []byte
	var scanBuf []byte
	var scannedBytes int64
	var pageCount int

	for {
		if pageCount&63 == 0 {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
		}
		if pageCount >= maxOpusPages {
			return 0, errors.New("opus/ogg page limit exceeded")
		}
		_, err := io.ReadFull(r, buf[:])
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			break
		}
		if err != nil {
			return 0, fmt.Errorf("failed to read opus/ogg page: %w", err)
		}
		scannedBytes += int64(len(buf))
		if scannedBytes > maxOpusSyncScanBytes {
			return 0, errors.New("opus/ogg scan byte limit exceeded")
		}

		// 检查 OGG 页面标识 "OggS"；未对齐时按块使用 bytes.Index 扫描，并限制最大扫描字节数防止 DoS
		if !bytes.Equal(buf[0:4], oggPageMagic) {
			if idx := bytes.Index(buf[1:], oggPageMagic); idx >= 0 {
				scannedBytes += int64(1 + idx)
				if scannedBytes > maxOpusSyncScanBytes {
					return 0, errors.New("opus/ogg sync scan limit exceeded")
				}
				if _, seekErr := r.Seek(int64(1+idx)-int64(len(buf)), io.SeekCurrent); seekErr != nil {
					break
				}
				continue
			}

			if scanBuf == nil {
				scanBuf = make([]byte, 3+oggSyncChunkSize)
			}
			copy(scanBuf[:3], buf[len(buf)-3:])
			overlap := 3
			scannedBytes += int64(len(buf) - 3)
			synced := false
			for {
				if scannedBytes >= maxOpusSyncScanBytes {
					return 0, errors.New("opus/ogg sync scan limit exceeded")
				}
				n, rerr := r.Read(scanBuf[overlap:])
				if n > 0 {
					scannedBytes += int64(n)
					total := overlap + n
					if idx := bytes.Index(scanBuf[:total], oggPageMagic); idx >= 0 {
						if _, seekErr := r.Seek(int64(idx)-int64(total), io.SeekCurrent); seekErr != nil {
							return 0, fmt.Errorf("failed to seek opus/ogg sync page: %w", seekErr)
						}
						synced = true
						break
					}
					if scannedBytes >= maxOpusSyncScanBytes {
						return 0, errors.New("opus/ogg sync scan limit exceeded")
					}
					if total >= 3 {
						copy(scanBuf[:3], scanBuf[total-3:total])
						overlap = 3
					} else {
						overlap = total
					}
				}
				if rerr == io.EOF {
					break
				}
				if rerr != nil {
					return 0, fmt.Errorf("failed to read opus/ogg page: %w", rerr)
				}
			}
			if !synced {
				break
			}
			continue
		}
		foundPage = true

		headerType := buf[5]
		granulePos := int64(binary.LittleEndian.Uint64(buf[6:14]))
		serial := binary.LittleEndian.Uint32(buf[14:18])

		stream := activeStreams[serial]
		if headerType&0x02 != 0 {
			// New chained logical bitstream (BOS): bank any previous stream's granule first.
			if stream != nil && stream.maxGranule > 0 {
				finishedGranuleSamples += stream.maxGranule
			}
			stream = &oggStreamState{}
			activeStreams[serial] = stream
		} else if stream == nil {
			stream = &oggStreamState{}
			activeStreams[serial] = stream
		}
		if granulePos > stream.maxGranule {
			stream.maxGranule = granulePos
		}
		if headerType&0x01 == 0 {
			stream.inPacket = false
			stream.hdrLen = 0
		}

		numSegments := int(buf[26])
		segmentTable := segBuf[:numSegments]
		if _, err := io.ReadFull(r, segmentTable); err != nil {
			break
		}
		scannedBytes += int64(numSegments)
		if scannedBytes > maxOpusSyncScanBytes {
			return 0, errors.New("opus/ogg scan byte limit exceeded")
		}

		var pageSize int
		for _, segSize := range segmentTable {
			pageSize += int(segSize)
		}
		scannedBytes += int64(pageSize)
		if scannedBytes > maxOpusSyncScanBytes {
			return 0, errors.New("opus/ogg scan byte limit exceeded")
		}
		if cap(pageBuf) < pageSize {
			pageBuf = make([]byte, pageSize)
		}
		pageData := pageBuf[:pageSize]
		if _, err := io.ReadFull(r, pageData); err != nil {
			break
		}
		pageCount++

		offset := 0
		for _, segSize := range segmentTable {
			s := int(segSize)
			if !stream.inPacket {
				stream.inPacket = true
				stream.hdrLen = 0
			}
			if stream.hdrLen < len(stream.hdr) && s > 0 {
				need := len(stream.hdr) - stream.hdrLen
				if need > s {
					need = s
				}
				copy(stream.hdr[stream.hdrLen:], pageData[offset:offset+need])
				stream.hdrLen += need
			}
			offset += s
			if s < 255 {
				totalPacketSamples += opusPacketSamples(stream.hdr[:stream.hdrLen])
				stream.inPacket = false
				stream.hdrLen = 0
			}
		}

		if headerType&0x04 != 0 {
			// EOS: bank this logical bitstream immediately.
			if stream.maxGranule > 0 {
				finishedGranuleSamples += stream.maxGranule
			}
			delete(activeStreams, serial)
		}
	}

	totalGranuleSamples := finishedGranuleSamples
	for _, stream := range activeStreams {
		if stream.maxGranule > 0 {
			totalGranuleSamples += stream.maxGranule
		}
	}
	effectiveSamples := totalGranuleSamples
	if totalPacketSamples > effectiveSamples {
		effectiveSamples = totalPacketSamples
	}
	if !foundPage || effectiveSamples <= 0 {
		return 0, errors.New("invalid opus/ogg stream: missing valid granule position")
	}

	// Opus 的采样率固定为 48000 Hz
	duration := float64(effectiveSamples) / 48000.0
	return duration, nil
}

// parseAIFFExtended80 decodes an 80-bit IEEE 754 extended-precision float (big-endian)
// used for sampleRate in AIFF COMM chunks.
func parseAIFFExtended80(b []byte) float64 {
	if len(b) < 10 {
		return 0
	}
	exp := int(binary.BigEndian.Uint16(b[0:2])&0x7fff) - 16383
	mantissa := binary.BigEndian.Uint64(b[2:10])
	if mantissa == 0 || exp < -63 || exp > 63 {
		return 0
	}
	val := math.Ldexp(float64(mantissa), exp-63)
	if b[0]&0x80 != 0 {
		val = -val
	}
	return val
}

// hasValidTrailingIFFChunks reports whether [dataStart+chunkSize, endPos) consists solely
// of well-formed big-endian IFF subchunks (e.g. MARK/NAME/AUTH/ANNO). When an AIFF file
// spoofs a tiny SSND chunk size in front of real PCM audio, the trailing bytes will not
// parse as valid IFF chunks summing to endPos.
func hasValidTrailingIFFChunks(r io.ReadSeeker, dataStart, chunkSize, endPos int64) bool {
	pos := dataStart + chunkSize
	if chunkSize%2 == 1 && pos < endPos {
		pos++
	}
	if pos >= endPos {
		return true
	}
	var hdr [8]byte
	for chunks := 0; pos < endPos; chunks++ {
		if chunks >= maxAIFFChunks || endPos-pos < 8 {
			return false
		}
		if _, err := r.Seek(pos, io.SeekStart); err != nil {
			return false
		}
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return false
		}
		for i := 0; i < 4; i++ {
			if hdr[i] < 0x20 || hdr[i] > 0x7e {
				return false
			}
		}
		subSize := int64(binary.BigEndian.Uint32(hdr[4:8]))
		next := pos + 8 + subSize
		if next > endPos {
			return false
		}
		if subSize%2 == 1 && next < endPos {
			next++
		}
		if next <= pos {
			return false
		}
		pos = next
	}
	return pos == endPos
}

// getAIFFDuration 纯标准库解析 AIFF / AIFC (FORM....AIFF/AIFC) 的 COMM（32-bit BE numSampleFrames +
// 80-bit IEEE 754 extended sampleRate）与实际 SSND 音频载荷长度获取时长，
// 同时防止伪造极小 COMM.numSampleFrames 或 SSND.chunkSize 规避计费 (R14-010)。
func getAIFFDuration(r io.ReadSeeker) (float64, error) {
	fileSize, err := r.Seek(0, io.SeekEnd)
	if err != nil {
		return 0, fmt.Errorf("failed to seek aiff file: %w", err)
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek aiff file: %w", err)
	}
	if fileSize < 12 {
		return 0, errors.New("invalid aiff file")
	}

	var formHdr [12]byte
	if _, err := io.ReadFull(r, formHdr[:]); err != nil {
		return 0, errors.New("invalid aiff file")
	}
	if string(formHdr[0:4]) != "FORM" {
		return 0, errors.New("invalid aiff file")
	}
	formType := string(formHdr[8:12])
	if formType != "AIFF" && formType != "AIFC" {
		return 0, errors.New("invalid aiff file")
	}

	var (
		hasCOMM         bool
		numChans        int64
		numSampleFrames uint64
		bitDepth        int64
		sampleRate      float64
		compressionType string
		ssndPCMBytes    int64
	)

	var hdr [8]byte
	var commBuf [22]byte
	pos := int64(12)
	for chunks := 0; pos+8 <= fileSize; chunks++ {
		if chunks >= maxAIFFChunks {
			return 0, errors.New("aiff chunk limit exceeded")
		}
		if _, err := r.Seek(pos, io.SeekStart); err != nil {
			return 0, fmt.Errorf("failed to seek aiff chunk: %w", err)
		}
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			break
		}
		chunkID := string(hdr[0:4])
		chunkSize := int64(binary.BigEndian.Uint32(hdr[4:8]))
		dataStart := pos + 8
		avail := fileSize - dataStart
		if avail < 0 {
			break
		}

		switch chunkID {
		case "COMM":
			if chunkSize < 18 || avail < 18 {
				return 0, errors.New("invalid aiff comm chunk")
			}
			readLen := chunkSize
			if readLen > avail {
				readLen = avail
			}
			if readLen > int64(len(commBuf)) {
				readLen = int64(len(commBuf))
			}
			if _, err := io.ReadFull(r, commBuf[:readLen]); err != nil {
				return 0, errors.New("invalid aiff comm chunk")
			}
			numChans = int64(binary.BigEndian.Uint16(commBuf[0:2]))
			numSampleFrames = uint64(binary.BigEndian.Uint32(commBuf[2:6]))
			bitDepth = int64(binary.BigEndian.Uint16(commBuf[6:8]))
			sampleRate = parseAIFFExtended80(commBuf[8:18])
			if formType == "AIFC" && readLen >= 22 {
				compressionType = string(commBuf[18:22])
			}
			hasCOMM = true
		case "SSND":
			var ssndHdr [8]byte
			ssndOffset := int64(0)
			if avail >= 8 {
				if _, err := io.ReadFull(r, ssndHdr[:]); err == nil {
					ssndOffset = int64(binary.BigEndian.Uint32(ssndHdr[0:4]))
				}
			}
			pcmStart := dataStart + 8 + ssndOffset
			if pcmStart <= fileSize {
				remaining := fileSize - pcmStart
				declared := chunkSize - 8 - ssndOffset
				if declared <= 0 {
					// If SSND chunkSize was forged to 0/tiny on the trailing chunk, use actual bytes.
					if chunkSize == 0 || dataStart+chunkSize >= fileSize || !hasValidTrailingIFFChunks(r, dataStart, chunkSize, fileSize) {
						declared = remaining
					}
				} else if declared < remaining && !hasValidTrailingIFFChunks(r, dataStart, chunkSize, fileSize) {
					declared = remaining
				}
				if declared > remaining {
					declared = remaining
				}
				if declared > ssndPCMBytes {
					ssndPCMBytes = declared
				}
			}
		}

		padded := chunkSize + (chunkSize & 1)
		if padded <= 0 && chunkID == "SSND" {
			break
		}
		nextPos := dataStart + padded
		if nextPos <= pos || nextPos > fileSize {
			break
		}
		pos = nextPos
	}

	if !hasCOMM || numChans <= 0 || math.IsNaN(sampleRate) || math.IsInf(sampleRate, 0) || sampleRate <= 0 {
		return 0, errors.New("invalid aiff file")
	}

	headerSec := float64(numSampleFrames) / sampleRate
	var pcmSec float64
	if ssndPCMBytes > 0 {
		bytesPerSample := int64(0)
		if bitDepth > 0 {
			bytesPerSample = (bitDepth + 7) / 8
		}
		if formType == "AIFC" {
			switch compressionType {
			case "", "NONE", "sowt", "twos", "raw ", "fl32", "FL32", "fl64", "FL64":
				// uncompressed PCM / IEEE float
			case "ulaw", "ULAW", "alaw", "ALAW":
				bytesPerSample = 1
			default:
				bytesPerSample = 0
			}
		}
		if bytesPerSample > 0 {
			bytesPerFrame := numChans * bytesPerSample
			if bytesPerFrame > 0 {
				d := float64(ssndPCMBytes) / (float64(bytesPerFrame) * sampleRate)
				if !math.IsNaN(d) && !math.IsInf(d, 0) && d > 0 {
					pcmSec = d
				}
			}
		}
	}

	duration := headerSec
	if pcmSec > duration {
		duration = pcmSec
	}
	if math.IsNaN(duration) || math.IsInf(duration, 0) || duration <= 0 {
		return 0, errors.New("invalid aiff duration")
	}
	return duration, nil
}

// getAACDuration 解析 AAC (ADTS格式) 文件以获取时长（纯 Go ADTS 7 字节帧头解析）。
func getAACDuration(r io.ReadSeeker) (float64, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return 0, fmt.Errorf("failed to seek aac file: %w", err)
	}

	// 限制最大读取字节数，防止超大恶意文件导致无界内存分配
	data, err := io.ReadAll(io.LimitReader(r, maxAACReadBytes+1))
	if err != nil {
		return 0, fmt.Errorf("failed to read aac file: %w", err)
	}
	if len(data) > maxAACReadBytes {
		return 0, fmt.Errorf("aac file exceeds maximum supported size (%d bytes)", maxAACReadBytes)
	}

	var totalFrames int64
	var sampleRate int

	for i := 0; i+7 <= len(data); {
		// ADTS syncword: 12 bits 0xFFF, layer bits (bits 1..2 of byte 1) must be 00.
		if data[i] != 0xFF || (data[i+1]&0xF6) != 0xF0 {
			i++
			continue
		}
		freqIdx := (data[i+2] >> 2) & 0x0F
		sr := aacSampleRates[freqIdx]
		frameLen := (int(data[i+3]&0x03) << 11) | (int(data[i+4]) << 3) | (int(data[i+5]) >> 5)
		if sr <= 0 || frameLen < 7 || i+frameLen > len(data) {
			i++
			continue
		}
		if sampleRate == 0 {
			sampleRate = sr
		}
		blocks := int64(data[i+6]&0x03) + 1
		totalFrames += blocks
		i += frameLen
	}

	if sampleRate == 0 || totalFrames == 0 {
		return 0, errors.New("no valid aac frames found")
	}

	// 每个 AAC raw_data_block 包含 1024 个采样
	totalSamples := totalFrames * 1024
	duration := float64(totalSamples) / float64(sampleRate)
	return duration, nil
}
