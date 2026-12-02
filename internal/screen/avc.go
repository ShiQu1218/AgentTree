package screen

import (
	"bufio"
	"errors"
	"fmt"
	"io"
)

const MaxAVCFrame = 8 << 20

const (
	flvTagVideo    = 9
	flvCodecAVC    = 7
	avcSeqHeader   = 0
	avcNALU        = 1
	avcEndOfSeq    = 2
	nalIDR         = 5
	flvTagHeader   = 11
	flvFileHeader  = 9 + 4 // header plus PreviousTagSize0
	flvPrevTagSize = 4
)

var annexBStart = []byte{0, 0, 0, 1}

// ReadAVC reads FFmpeg's FLV output of an H.264 stream and emits each frame as an Annex B
// access unit as soon as its tag is complete. FLV tags carry their length, so unlike a raw
// Annex B stream no frame waits for the next one, which matters when the capture goes idle.
// SPS/PPS from the sequence header are prepended to every IDR frame.
func ReadAVC(r io.Reader, emit func([]byte, bool) error) error {
	br := bufio.NewReaderSize(r, 64<<10)
	var head [flvFileHeader]byte
	if _, err := io.ReadFull(br, head[:]); err != nil {
		if err == io.EOF {
			return nil
		}
		return fmt.Errorf("read FLV header: %w", err)
	}
	if string(head[:3]) != "FLV" || head[5] != 0 || head[6] != 0 || head[7] != 0 || head[8] != 9 {
		return errors.New("invalid FLV header")
	}
	var params []byte
	lengthSize := 0
	for {
		var tag [flvTagHeader]byte
		if _, err := io.ReadFull(br, tag[:]); err != nil {
			if err == io.EOF {
				return nil
			}
			return fmt.Errorf("read FLV tag: %w", err)
		}
		size := int(tag[1])<<16 | int(tag[2])<<8 | int(tag[3])
		if size > MaxAVCFrame {
			return errors.New("H264 access unit exceeds limit")
		}
		body := make([]byte, size+flvPrevTagSize)
		if _, err := io.ReadFull(br, body); err != nil {
			return fmt.Errorf("read FLV tag body: %w", err)
		}
		body = body[:size]
		if tag[0]&0x1f != flvTagVideo {
			continue
		}
		if size < 5 || body[0]&0x0f != flvCodecAVC {
			return errors.New("FLV video is not H264")
		}
		switch body[1] {
		case avcSeqHeader:
			p, n, err := parseAVCConfig(body[5:])
			if err != nil {
				return err
			}
			params, lengthSize = p, n
		case avcNALU:
			if lengthSize == 0 {
				return errors.New("H264 frame before sequence header")
			}
			unit, key, err := avccToAnnexB(body[5:], lengthSize, params)
			if err != nil {
				return err
			}
			if len(unit) == 0 {
				continue
			}
			if err := emit(unit, key); err != nil {
				return err
			}
		case avcEndOfSeq:
		default:
			return errors.New("unknown FLV AVC packet type")
		}
	}
}

// parseAVCConfig returns the SPS/PPS of an AVCDecoderConfigurationRecord in Annex B form and the NAL length size.
func parseAVCConfig(b []byte) ([]byte, int, error) {
	bad := errors.New("invalid H264 sequence header")
	if len(b) < 6 || b[0] != 1 {
		return nil, 0, bad
	}
	lengthSize := int(b[4]&3) + 1
	var params []byte
	p := 5
	for _, mask := range []byte{0x1f, 0xff} { // SPS count is 5 bits, PPS count is a full byte
		if p >= len(b) {
			return nil, 0, bad
		}
		count := int(b[p] & mask)
		p++
		for range count {
			if p+2 > len(b) {
				return nil, 0, bad
			}
			n := int(b[p])<<8 | int(b[p+1])
			p += 2
			if n == 0 || p+n > len(b) {
				return nil, 0, bad
			}
			params = append(append(params, annexBStart...), b[p:p+n]...)
			p += n
		}
	}
	return params, lengthSize, nil
}

// avccToAnnexB converts length-prefixed NAL units to start-code form, prepending params to IDR frames.
func avccToAnnexB(b []byte, lengthSize int, params []byte) ([]byte, bool, error) {
	key := false
	for p := 0; p < len(b); {
		n, next, err := nalLength(b, p, lengthSize)
		if err != nil {
			return nil, false, err
		}
		key = key || b[next]&0x1f == nalIDR
		p = next + n
	}
	out := make([]byte, 0, len(b)+len(params)+len(b)/8)
	if key {
		out = append(out, params...)
	}
	for p := 0; p < len(b); {
		n, next, _ := nalLength(b, p, lengthSize)
		out = append(append(out, annexBStart...), b[next:next+n]...)
		p = next + n
	}
	return out, key, nil
}

func nalLength(b []byte, p, lengthSize int) (int, int, error) {
	if p+lengthSize > len(b) {
		return 0, 0, errors.New("truncated H264 NAL length")
	}
	n := 0
	for _, c := range b[p : p+lengthSize] {
		n = n<<8 | int(c)
	}
	next := p + lengthSize
	if n == 0 || next+n > len(b) {
		return 0, 0, errors.New("invalid H264 NAL length")
	}
	return n, next, nil
}
