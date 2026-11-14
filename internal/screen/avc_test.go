package screen

import (
	"bytes"
	"io"
	"testing"
)

type byteReader struct{ io.Reader }

func (r byteReader) Read(p []byte) (int, error) { return r.Reader.Read(p[:min(1, len(p))]) }
func TestAVCAccessUnitsAcrossReadBoundaries(t *testing.T) {
	data := []byte{0, 0, 0, 1, 9, 0xf0, 0, 0, 1, 7, 0x42, 0, 0, 1, 8, 0x12, 0, 0, 1, 5, 0x55, 0, 0, 0, 1, 9, 0xf0, 0, 0, 1, 1, 0x66, 0, 0, 1, 9, 0xf0, 0, 0, 1, 5, 0x77}
	var keys []bool
	err := ReadAVC(byteReader{bytes.NewReader(data)}, func(unit []byte, key bool) error {
		if !bytes.Contains(unit, []byte{0, 0, 1, 9}) {
			t.Fatal("AUD lost")
		}
		keys = append(keys, key)
		return nil
	})
	if err != nil || len(keys) != 3 || !keys[0] || keys[1] || !keys[2] {
		t.Fatalf("%v %v", keys, err)
	}
	if ReadAVC(bytes.NewReader(bytes.Repeat([]byte{1}, MaxAVCFrame+1)), func([]byte, bool) error { return nil }) == nil {
		t.Fatal("accepted oversized frame")
	}
}
