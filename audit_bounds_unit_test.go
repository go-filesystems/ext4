package filesystem_ext4

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/go-volumes/safeio"
)

// checkBlockRun: a zero blocks_count means "undeclared" and accepts anything;
// a declared one refuses runs that start or end past it, and cannot wrap.
func TestAuditCheckBlockRun(t *testing.T) {
	if err := (&superblock{}).checkBlockRun(1<<60, 1<<60); err != nil {
		t.Fatalf("undeclared size refused: %v", err)
	}
	sb := &superblock{BlocksCount: 100}
	for _, c := range []struct {
		start, count uint64
		ok           bool
	}{
		{0, 100, true}, {99, 1, true}, {100, 1, false}, {99, 2, false},
		{0, 101, false}, {^uint64(0), 2, false}, {1, ^uint64(0), false},
	} {
		err := sb.checkBlockRun(c.start, c.count)
		if c.ok != (err == nil) || (err != nil && !errors.Is(err, safeio.ErrOutOfBounds)) {
			t.Fatalf("checkBlockRun(%d,%d) = %v, ok want %v", c.start, c.count, err, c.ok)
		}
	}
}

// The raw block accessors refuse a block outside the filesystem even when the
// backing store is larger.
func TestAuditRawBlockBounds(t *testing.T) {
	const bs = 1024
	sb := &superblock{BlockSize: bs, BlocksCount: 8}
	f := &memFile{buf: make([]byte, 64*bs)}
	if _, err := readRawBlock(f, 0, sb, 8); !errors.Is(err, safeio.ErrOutOfBounds) {
		t.Fatalf("read past end: %v", err)
	}
	if err := writeRawBlock(f, 0, sb, 8, make([]byte, bs)); !errors.Is(err, safeio.ErrOutOfBounds) {
		t.Fatalf("write past end: %v", err)
	}
	for _, b := range f.buf {
		if b != 0 {
			t.Fatal("backing store modified")
		}
	}
	if _, err := readRawBlock(f, 0, sb, 7); err != nil {
		t.Fatalf("read last block: %v", err)
	}
}

// A block-map pointer (data or indirect) past blocks_count is refused as out
// of bounds, not as a budget overrun: the device is large enough to hold it.
func TestAuditBlockMapPointerPastEnd(t *testing.T) {
	const bs = 1024
	le := binary.LittleEndian
	sb := &superblock{BlockSize: bs, InodeSize: 256, BlocksCount: 40, deviceBytes: 200 * bs}

	// Direct pointer past the end.
	in := bombInode(0, 2*bs)
	le.PutUint32(in.raw[inodeOffBlock:], 5)
	le.PutUint32(in.raw[inodeOffBlock+4:], 50)
	f := &memFile{buf: make([]byte, 200*bs)}
	if _, err := in.blockMapExtents(f, 0, sb); !errors.Is(err, safeio.ErrOutOfBounds) {
		t.Fatalf("direct: err = %v, want ErrOutOfBounds", err)
	}

	// Single-indirect pointer past the end.
	in = bombInode(0, 13*bs)
	for i := 0; i < 12; i++ {
		le.PutUint32(in.raw[inodeOffBlock+i*4:], uint32(1+i))
	}
	le.PutUint32(in.raw[inodeOffBlock+12*4:], 60)
	// The walk's own check must name the indirect block (readRawBlock would
	// refuse it too, one layer down, with a different message).
	if _, err := in.blockMapExtents(f, 0, sb); !errors.Is(err, safeio.ErrOutOfBounds) || !strings.Contains(err.Error(), "block map indirect block") {
		t.Fatalf("indirect: err = %v, want ErrOutOfBounds from the walk", err)
	}
}
