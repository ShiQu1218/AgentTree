package screen

import (
	"bytes"
	"encoding/binary"
	"io"
	"testing"
	"time"
)

type byteReader struct{ io.Reader }

func (r byteReader) Read(p []byte) (int, error) { return r.Reader.Read(p[:min(1, len(p))]) }

var (
	testSPS = []byte{0x67, 0x4d, 0x40, 0x34}
	testPPS = []byte{0x68, 0xee, 0x3c}
)

func flvHeader() []byte { return []byte{'F', 'L', 'V', 1, 1, 0, 0, 0, 9, 0, 0, 0, 0} }

func flvTag(kind byte, body []byte) []byte {
	tag := []byte{kind, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body)), 0, 0, 0, 0, 0, 0, 0}
	tag = append(tag, body...)
	return binary.BigEndian.AppendUint32(tag, uint32(len(body)+flvTagHeader))
}

func flvSeqHeader() []byte {
	body := []byte{0x17, avcSeqHeader, 0, 0, 0, 1, 0x4d, 0x40, 0x34, 0xff, 0xe1}
	body = binary.BigEndian.AppendUint16(body, uint16(len(testSPS)))
	body = append(append(body, testSPS...), 1)
	body = binary.BigEndian.AppendUint16(body, uint16(len(testPPS)))
	return flvTag(flvTagVideo, append(body, testPPS...))
}

func flvFrame(nals ...[]byte) []byte {
	body := []byte{0x27, avcNALU, 0, 0, 0}
	for _, n := range nals {
		if n[0]&0x1f == nalIDR {
			body[0] = 0x17
		}
		body = binary.BigEndian.AppendUint32(body, uint32(len(n)))
		body = append(body, n...)
	}
	return flvTag(flvTagVideo, body)
}

func annexB(nals ...[]byte) []byte {
	var out []byte
	for _, n := range nals {
		out = append(append(out, annexBStart...), n...)
	}
	return out
}

func TestReadAVCConvertsFLVFramesAcrossReadBoundaries(t *testing.T) {
	sei, idr1, idr2, p := []byte{0x06, 0x05}, []byte{0x65, 0x88, 0x01}, []byte{0x65, 0x88, 0x02}, []byte{0x41, 0x9a}
	var stream []byte
	stream = append(stream, flvHeader()...)
	stream = append(stream, flvTag(18, []byte("onMetaData"))...)
	stream = append(stream, flvSeqHeader()...)
	stream = append(stream, flvFrame(sei, idr1, idr2)...)
	stream = append(stream, flvFrame(p)...)
	stream = append(stream, flvFrame(idr1)...)
	var units [][]byte
	var keys []bool
	err := ReadAVC(byteReader{bytes.NewReader(stream)}, func(unit []byte, key bool) error {
		units = append(units, bytes.Clone(unit))
		keys = append(keys, key)
		return nil
	})
	if err != nil || len(units) != 3 || !keys[0] || keys[1] || !keys[2] {
		t.Fatalf("keys %v err %v", keys, err)
	}
	want := [][]byte{annexB(testSPS, testPPS, sei, idr1, idr2), annexB(p), annexB(testSPS, testPPS, idr1)}
	for i := range want {
		if !bytes.Equal(units[i], want[i]) {
			t.Fatalf("unit %d = %x, want %x", i, units[i], want[i])
		}
	}
}

func TestReadAVCEmitsFrameBeforeIdleStreamContinues(t *testing.T) {
	pr, pw := io.Pipe()
	got := make(chan bool, 1)
	done := make(chan error, 1)
	go func() {
		done <- ReadAVC(pr, func(_ []byte, key bool) error { got <- key; return nil })
	}()
	go func() {
		_, _ = pw.Write(append(append(flvHeader(), flvSeqHeader()...), flvFrame([]byte{0x65, 0x88})...))
	}()
	select {
	case key := <-got:
		if !key {
			t.Fatal("IDR not marked as key")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("frame held back until more data arrived")
	}
	pw.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestReadAVCRejectsMalformedStreams(t *testing.T) {
	big := flvTag(flvTagVideo, nil)
	big[1], big[2], big[3] = 0x80, 0, 1 // MaxAVCFrame+1
	cases := map[string][]byte{
		"bad header":          []byte("FLX\x01\x01\x00\x00\x00\x09\x00\x00\x00\x00"),
		"oversized tag":       append(flvHeader(), big...),
		"frame before header": append(flvHeader(), flvFrame([]byte{0x65})...),
		"truncated tag":       append(flvHeader(), flvSeqHeader()[:8]...),
		"bad NAL length":      append(append(flvHeader(), flvSeqHeader()...), flvTag(flvTagVideo, []byte{0x17, avcNALU, 0, 0, 0, 0, 0, 0, 9, 0x65})...),
		"not H264":            append(flvHeader(), flvTag(flvTagVideo, []byte{0x1c, avcNALU, 0, 0, 0})...),
		"bad sequence header": append(flvHeader(), flvTag(flvTagVideo, []byte{0x17, avcSeqHeader, 0, 0, 0, 1, 0x4d, 0x40, 0x34, 0xff, 0xe1, 0, 9})...),
	}
	for name, stream := range cases {
		if err := ReadAVC(bytes.NewReader(stream), func([]byte, bool) error { return nil }); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := ReadAVC(bytes.NewReader(nil), func([]byte, bool) error { return nil }); err != nil {
		t.Fatalf("empty stream: %v", err)
	}
}
