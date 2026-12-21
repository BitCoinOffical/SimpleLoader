package handlers

import (
	"context"
	"encoding/binary"
	"io"
	"testing"
	"time"
)

func TestMP4Duration(t *testing.T) {
	box := func(tag string, raw []byte) []byte {
		data := make([]byte, len(raw)+8)
		binary.BigEndian.PutUint32(data, uint32(len(data)))
		copy(data[4:], tag)
		copy(data[8:], raw)
		return data
	}
	for _, v := range []byte{0, 1} {
		header := make([]byte, 32)
		header[0] = v
		if v == 0 {
			binary.BigEndian.PutUint32(header[12:], 1000)
			binary.BigEndian.PutUint32(header[16:], 18202)
		} else {
			binary.BigEndian.PutUint32(header[20:], 1000)
			binary.BigEndian.PutUint64(header[24:], 18202)
		}
		movie := append(box("ftyp", nil), box("moov", box("mvhd", header))...)
		if d := mp4Duration(movie); d != 18.202 {
			t.Errorf("v%d duration %v", v, d)
		}
		for n := 0; n < len(movie); n++ {
			if mp4Duration(movie[:n]) != 0 {
				t.Fatalf("truncated at %d", n)
			}
		}
	}
	for _, data := range [][]byte{make([]byte, 48), box("moov", box("mvhd", make([]byte, 32))), box("mdat", nil)} {
		if mp4Duration(data) != 0 {
			t.Fatalf("accepted invalid header")
		}
	}
}

func TestBrowserOwnsRetryBudget(t *testing.T) {
	for i := 0; i <= 2; i++ {
		ctx := context.WithValue(context.Background(), clientAttemptKey{}, i)
		calls := 0
		_, err := (&VideoHandler{}).retryStartup(ctx, io.Discard, func(_ context.Context, w io.Writer, variant int) (int64, error) {
			calls++
			if variant != i%2 {
				t.Errorf("try %d used variant %d", i, variant)
			}
			return 0, io.ErrUnexpectedEOF
		}, time.Second, 0)
		if err == nil || calls != 1 {
			t.Fatalf("try %d, calls %d, err %v", i, calls, err)
		}
	}
}
