package tags

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// benchWAV writes a minimal tagged WAV (100ms of silence) and returns its
// path. Kept local so benchmarks do not depend on test helpers.
func benchWAV(b *testing.B) string {
	b.Helper()
	path := filepath.Join(b.TempDir(), "song.wav")

	const sampleRate = 44100
	const samples = sampleRate / 10 // 100ms of silence
	data := make([]byte, samples*2) // mono, 16-bit

	var buf bytes.Buffer
	buf.WriteString("RIFF")
	sizes := make([]byte, 4)
	binary.LittleEndian.PutUint32(sizes, uint32(36+len(data)))
	buf.Write(sizes)
	buf.WriteString("WAVEfmt ")
	binary.LittleEndian.PutUint32(sizes, 16)
	buf.Write(sizes)
	meta := make([]byte, 16)
	binary.LittleEndian.PutUint16(meta[0:], 1) // PCM
	binary.LittleEndian.PutUint16(meta[2:], 1) // mono
	binary.LittleEndian.PutUint32(meta[4:], sampleRate)
	binary.LittleEndian.PutUint32(meta[8:], sampleRate*2)
	binary.LittleEndian.PutUint16(meta[12:], 2) // block align
	binary.LittleEndian.PutUint16(meta[14:], 16)
	buf.Write(meta)
	buf.WriteString("data")
	binary.LittleEndian.PutUint32(sizes, uint32(len(data)))
	buf.Write(sizes)
	buf.Write(data)
	if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
		b.Fatal(err)
	}
	if err := WriteTags(context.Background(), path, map[string][]string{
		"TITLE": {"A Track"}, "ARTIST": {"An Artist"}, "ALBUM": {"An Album"},
	}); err != nil {
		b.Fatal(err)
	}
	return path
}

func BenchmarkRead(b *testing.B) {
	path := benchWAV(b)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Read(context.Background(), path); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkWriteTags(b *testing.B) {
	path := benchWAV(b)
	tags := map[string][]string{"TITLE": {"Written"}, "ARTIST": {"Writer"}}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if err := WriteTags(context.Background(), path, tags); err != nil {
			b.Fatal(err)
		}
	}
}
