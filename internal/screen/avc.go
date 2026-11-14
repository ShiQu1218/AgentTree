package screen

import (
	"bytes"
	"errors"
	"io"
)

const MaxAVCFrame = 8 << 20

// ReadAVC emits complete Annex B access units. NVENC inserts an AUD before every picture.
func ReadAVC(r io.Reader, emit func([]byte, bool) error) error {
	var pending, unit []byte
	picture, key := false, false
	appendNAL := func(nal []byte) error {
		start := bytes.Index(nal, []byte{0, 0, 1})
		if start < 0 || start+3 >= len(nal) {
			return errors.New("invalid H264 NAL")
		}
		kind := nal[start+3] & 31
		if kind == 9 && picture {
			if err := emit(unit, key); err != nil {
				return err
			}
			unit = nil
			picture = false
			key = false
		}
		if len(unit)+len(nal) > MaxAVCFrame {
			return errors.New("H264 access unit exceeds limit")
		}
		unit = append(unit, nal...)
		picture = picture || kind == 1 || kind == 5
		key = key || kind == 5
		return nil
	}
	buf := make([]byte, 64<<10)
	for {
		n, err := r.Read(buf)
		pending = append(pending, buf[:n]...)
		if len(pending) > MaxAVCFrame {
			return errors.New("H264 NAL exceeds limit")
		}
		for {
			first := bytes.Index(pending, []byte{0, 0, 1})
			if first < 0 {
				break
			}
			next := bytes.Index(pending[first+3:], []byte{0, 0, 1})
			if next < 0 {
				break
			}
			next += first + 3
			if next > 0 && pending[next-1] == 0 {
				next--
			}
			if e := appendNAL(pending[:next]); e != nil {
				return e
			}
			pending = pending[next:]
		}
		if err != nil {
			if err != io.EOF {
				return err
			}
			if len(pending) > 0 {
				if e := appendNAL(pending); e != nil {
					return e
				}
			}
			if picture {
				return emit(unit, key)
			}
			return nil
		}
	}
}
