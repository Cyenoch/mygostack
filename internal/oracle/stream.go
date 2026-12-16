// Package oracle implements a zero-reflection, zero-dependency model-based
// verification harness for MyGo Stack built on Go 1.27 testing.F and testing/synctest.
package oracle

import (
	"cmp"
	"encoding/binary"
	"math/rand/v2"
	"time"
)

const defaultStreamBytes = 512

// ByteStream deterministically decodes typed operation sequences from testing.F
// fuzz buffers or ChaCha8 fixed-seed streams, padding with 0 once exhausted.
type ByteStream struct {
	buf []byte
	pos int
}

func NewByteStream(buf []byte) *ByteStream { return &ByteStream{buf: buf} }

// StreamFromSeed derives an isolated ChaCha8 stream from (domain, seed) so
// adding constructed histories never shifts sibling streams.
func StreamFromSeed(domain string, seed uint64, size int) *ByteStream {
	size = cmp.Or(max(size, 0), defaultStreamBytes)
	var key [32]byte
	var h uint64 = 14695981039346656037
	for i := 0; i < len(domain); i++ {
		h = (h ^ uint64(domain[i])) * 1099511628211
	}
	copy(key[:16], domain)
	binary.LittleEndian.PutUint64(key[16:24], h)
	binary.LittleEndian.PutUint64(key[24:32], seed)
	buf := make([]byte, size)
	_, _ = rand.NewChaCha8(key).Read(buf)
	return &ByteStream{buf: buf}
}

func (b *ByteStream) Exhausted() bool { return b == nil || b.pos >= len(b.buf) }

func (b *ByteStream) Byte() byte {
	if b.Exhausted() {
		return 0
	}
	v := b.buf[b.pos]
	b.pos++
	return v
}

func (b *ByteStream) Bool() bool { return (b.Byte() & 1) == 1 }

func (b *ByteStream) Uint32() uint32 {
	return uint32(b.Byte()) | uint32(b.Byte())<<8 | uint32(b.Byte())<<16 | uint32(b.Byte())<<24
}

func (b *ByteStream) IntRange(lo, hi int) int {
	if hi <= lo {
		return lo
	}
	return lo + int(uint64(b.Uint32())%uint64(hi-lo+1))
}

// Len collapses to minLen once exhausted so empty fuzz seeds stay minimal.
func (b *ByteStream) Len(minLen, maxLen int) int {
	minLen = max(minLen, 0)
	if maxLen <= minLen || b.Exhausted() {
		return minLen
	}
	return b.IntRange(minLen, maxLen)
}

func (b *ByteStream) DurationMs(loMs, hiMs int) time.Duration {
	return time.Duration(b.IntRange(loMs, hiMs)) * time.Millisecond
}

func (b *ByteStream) ASCII(minLen, maxLen int, alphabet string) string {
	if len(alphabet) == 0 {
		return ""
	}
	out := make([]byte, b.Len(minLen, maxLen))
	for i := range out {
		out[i] = alphabet[int(b.Byte())%len(alphabet)]
	}
	return string(out)
}

func Pick[T any](b *ByteStream, items ...T) T {
	if len(items) == 0 {
		panic("oracle.Pick: empty items")
	}
	return items[b.IntRange(0, len(items)-1)]
}
