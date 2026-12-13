// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"
)

// failWrites makes every write fail, to reach the error paths of the free loops.
type failWrites struct{ readerWriterAt }

func (failWrites) WriteAt([]byte, int64) (int, error) { return 0, errors.New("injected write failure") }

// blockMapInode returns a fresh regular-file inode of fs rewritten as a block
// map whose i_block holds ptrs and whose size is size.
func blockMapInode(t *testing.T, fs *ext4FS, path string, size uint64, ptrs []uint32) *inode {
	t.Helper()
	if err := fs.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := lookupPath(fs.f, fs.partOffset, fs.sb, path)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	for i := 0; i < 60; i++ {
		in.raw[inodeOffBlock+i] = 0
	}
	le.PutUint32(in.raw[inodeOffFlags:], le.Uint32(in.raw[inodeOffFlags:])&^InodeFlagExtents)
	for i, p := range ptrs {
		le.PutUint32(in.raw[inodeOffBlock+i*4:], p)
	}
	in.size = size
	return in
}

func TestAuditFreeBlockMapEdges(t *testing.T) {
	fs, cleanup := NewTempFS(t)
	defer cleanup()
	bs := uint64(fs.sb.BlockSize)
	le := binary.LittleEndian

	owned := func(n uint32) []uint64 {
		b, err := allocBlocks(fs.f, fs.partOffset, fs.sb, n)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	t.Run("size zero still frees the pointers it holds", func(t *testing.T) {
		b := owned(1)
		in := blockMapInode(t, fs, "/z", 0, []uint32{uint32(b[0])})
		before := freeBlocksFromBitmaps(t, fs)
		if err := freeInodeBlocks(fs.f, fs.partOffset, fs.sb, in); err != nil {
			t.Fatal(err)
		}
		if got := freeBlocksFromBitmaps(t, fs); got != before+1 {
			t.Fatalf("free = %d, want %d", got, before+1)
		}
	})

	t.Run("inline data owns no blocks", func(t *testing.T) {
		b := owned(1)
		in := blockMapInode(t, fs, "/inl", 10, []uint32{uint32(b[0])})
		le.PutUint32(in.raw[inodeOffFlags:], le.Uint32(in.raw[inodeOffFlags:])|InodeFlagInlineData)
		before := freeBlocksFromBitmaps(t, fs)
		if err := freeInodeBlocks(fs.f, fs.partOffset, fs.sb, in); err != nil {
			t.Fatal(err)
		}
		if got := freeBlocksFromBitmaps(t, fs); got != before {
			t.Fatalf("free = %d, want %d (inline inode freed a block)", got, before)
		}
	})

	t.Run("fast symlink target is not a block map", func(t *testing.T) {
		b := owned(1)
		in := blockMapInode(t, fs, "/fast", 20, []uint32{uint32(b[0])})
		in.mode = 0xA000 | 0o777
		before := freeBlocksFromBitmaps(t, fs)
		if err := freeInodeBlocks(fs.f, fs.partOffset, fs.sb, in); err != nil {
			t.Fatal(err)
		}
		if got := freeBlocksFromBitmaps(t, fs); got != before {
			t.Fatalf("free = %d, want %d (fast symlink freed a block)", got, before)
		}
	})

	t.Run("hostile map is refused with nothing freed", func(t *testing.T) {
		b := owned(1)
		in := blockMapInode(t, fs, "/bad", 2*bs, []uint32{uint32(b[0]), 0xFFFFFFF0})
		before := freeBlocksFromBitmaps(t, fs)
		if err := freeInodeBlocks(fs.f, fs.partOffset, fs.sb, in); err == nil {
			t.Fatal("freeInodeBlocks accepted a pointer past the end of the filesystem")
		}
		if got := freeBlocksFromBitmaps(t, fs); got != before {
			t.Fatalf("free = %d, want %d (a refused map freed blocks)", got, before)
		}
	})

	t.Run("write failure while freeing data blocks", func(t *testing.T) {
		b := owned(1)
		in := blockMapInode(t, fs, "/wd", bs, []uint32{uint32(b[0])})
		if err := freeBlockMapBlocks(failWrites{fs.f}, fs.partOffset, fs.sb, in); err == nil {
			t.Fatal("a failed bitmap write was ignored (data block)")
		}
	})

	t.Run("write failure while freeing indirect blocks", func(t *testing.T) {
		// Only the indirect block is mapped; it holds no data pointers, so the
		// failure can come only from freeing the indirect block itself.
		ind := owned(1)
		in := blockMapInode(t, fs, "/wi", 13*bs, nil)
		le.PutUint32(in.raw[inodeOffBlock+12*4:], uint32(ind[0]))
		if err := freeBlockMapBlocks(failWrites{fs.f}, fs.partOffset, fs.sb, in); err == nil {
			t.Fatal("a failed bitmap write was ignored (indirect block)")
		}
	})
}

// encodeInodeTime must not write the _extra word unless the inode announces it.
func TestAuditEncodeInodeTimeExtraGate(t *testing.T) {
	const base, extra = 0x08, 0x8C
	want := time.Unix(1_700_000_000, 123_456_789)
	for _, tc := range []struct {
		extraIsize uint16
		wantExtra  bool
	}{{0, false}, {32, true}} {
		raw := make([]byte, 256)
		binary.LittleEndian.PutUint16(raw[inodeOffExtraIsize:], tc.extraIsize)
		encodeInodeTime(raw, base, extra, want)
		wrote := !bytes.Equal(raw[extra:extra+4], make([]byte, 4))
		if wrote != tc.wantExtra {
			t.Fatalf("extra_isize=%d: _extra written=%v, want %v", tc.extraIsize, wrote, tc.wantExtra)
		}
	}
}
