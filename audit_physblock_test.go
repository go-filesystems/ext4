// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime/debug"
	"testing"

	"github.com/go-volumes/safeio"
)

// hostileDirImage formats an image (no metadata_csum, so no checksum can veto
// a bad pointer), creates /d with one file, then points /d's only leaf extent
// at physBlock. It returns the open filesystem, the image path and the image
// size before the pointer was changed.
func hostileDirImage(t *testing.T, physBlock uint64) (*ext4FS, string, int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "hostile.img")
	fsi, err := Format(path, 4096*4096, FormatConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { fsi.Close() })
	fs := fsi.(*ext4FS)
	if err := fs.MkDir("/d", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := fs.WriteFile("/d/a", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// The image file is larger than the filesystem (a partition inside a disk):
	// seed an empty-directory block just past blocks_count, as another
	// partition's bytes would be, so a stray read parses and a stray write lands.
	if physBlock >= fs.sb.BlocksCount && physBlock < fs.sb.BlocksCount+1<<16 {
		bs := int64(fs.sb.BlockSize)
		blk := make([]byte, bs)
		binary.LittleEndian.PutUint16(blk[4:], uint16(bs)) // one empty entry, reclen = block
		if _, err := fs.f.WriteAt(blk, int64(physBlock)*bs); err != nil {
			t.Fatal(err)
		}
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	in, err := lookupPath(fs.f, fs.partOffset, fs.sb, "/d")
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	leaf := inodeOffBlock + 12
	le.PutUint16(in.raw[leaf+6:], uint16(physBlock>>32))
	le.PutUint32(in.raw[leaf+8:], uint32(physBlock))
	if err := writeInode(fs.f, fs.partOffset, fs.sb, in); err != nil {
		t.Fatal(err)
	}
	return fs, path, st.Size()
}

// TestAuditPhysBlockPastBlocksCount: a directory whose leaf extent lies past
// blocks_count must be refused by every read and write path, and nothing may
// be written outside the image. (Audit 2026-12-11 H8.)
func TestAuditPhysBlockPastBlocksCount(t *testing.T) {
	probe, _, _ := hostileDirImage(t, 1)
	bc := probe.sb.BlocksCount
	for _, tc := range []struct {
		name string
		phys uint64
	}{
		{"just past", bc},
		{"past, inside the file", bc + 1000},
		{"far past, beyond the file", bc + 1<<20},
		{"48-bit", 1<<47 + 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, path, size := hostileDirImage(t, tc.phys)
			if _, err := fs.ListDir("/d"); !errors.Is(err, safeio.ErrOutOfBounds) {
				t.Errorf("ListDir: want ErrOutOfBounds, got %v", err)
			}
			if err := fs.WriteFile("/d/b", []byte("y"), 0o644); err == nil {
				t.Errorf("WriteFile into hostile dir succeeded")
			}
			if err := fs.DeleteFile("/d/a"); err == nil {
				t.Errorf("DeleteFile in hostile dir succeeded")
			}
			if err := fs.MkDir("/d/sub", 0o755); err == nil {
				t.Errorf("MkDir in hostile dir succeeded")
			}
			if err := fs.Rename("/d/a", "/d/c"); err == nil {
				t.Errorf("Rename in hostile dir succeeded")
			}
			st, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if st.Size() != size {
				t.Errorf("image grew from %d to %d: a block was written outside the image", size, st.Size())
			}
			if tc.phys < bc+1<<16 {
				bs := int64(fs.sb.BlockSize)
				got := make([]byte, bs)
				if _, err := fs.f.ReadAt(got, int64(tc.phys)*bs); err != nil {
					t.Fatal(err)
				}
				want := make([]byte, bs)
				binary.LittleEndian.PutUint16(want[4:], uint16(bs))
				if string(got) != string(want) {
					t.Errorf("block %d past blocks_count (%d) was modified", tc.phys, bc)
				}
			}
		})
	}
}

// TestAuditExtentRunStraddlesEnd: a multi-block leaf that starts inside the
// image but ends past it is refused at parse time.
func TestAuditExtentRunStraddlesEnd(t *testing.T) {
	fs, _, _ := hostileDirImage(t, 1)
	bc := fs.sb.BlocksCount
	in, err := lookupPath(fs.f, fs.partOffset, fs.sb, "/d")
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	leaf := inodeOffBlock + 12
	le.PutUint16(in.raw[leaf+4:], 8)
	le.PutUint32(in.raw[leaf+8:], uint32(bc-2))
	if _, err := in.extents(fs.f, fs.partOffset, fs.sb); !errors.Is(err, safeio.ErrOutOfBounds) {
		t.Fatalf("want ErrOutOfBounds, got %v", err)
	}
}

// TestAuditBGDLocationsPastEnd: a block group descriptor that places a bitmap
// or the inode table outside the filesystem is refused when it is read, so no
// allocation, free or inode access ever dereferences it. Runs under a memory
// limit: the refusal must not allocate for the bogus location.
func TestAuditBGDLocationsPastEnd(t *testing.T) {
	old := debug.SetMemoryLimit(256 << 20)
	defer debug.SetMemoryLimit(old)
	for _, tc := range []struct {
		name string
		off  int // descriptor field offset
	}{
		{"block bitmap", 0}, {"inode bitmap", 4}, {"inode table", 8},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fs, _, _ := hostileDirImage(t, 1)
			raw := make([]byte, fs.sb.DescSize)
			off := bgdOffset(fs.sb, 0)
			if _, err := fs.f.ReadAt(raw, off); err != nil {
				t.Fatal(err)
			}
			binary.LittleEndian.PutUint32(raw[tc.off:], uint32(fs.sb.BlocksCount)+7)
			if _, err := fs.f.WriteAt(raw, off); err != nil {
				t.Fatal(err)
			}
			if _, err := readBGD(fs.f, fs.partOffset, fs.sb, 0); !errors.Is(err, safeio.ErrOutOfBounds) {
				t.Fatalf("readBGD: want ErrOutOfBounds, got %v", err)
			}
		})
	}
}
