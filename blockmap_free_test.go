// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// Deleting a classic ext2/ext3 block-map file used to skip freeInodeBlocks
// silently, leaking every data and indirect block. (Audit 2026-12-11.)
func TestAuditDeleteBlockMapFileFreesBlocks(t *testing.T) {
	fs, cleanup := NewTempFS(t)
	defer cleanup()
	bs := int(fs.sb.BlockSize)
	base := freeBlocksFromBitmaps(t, fs)

	const nblocks = 14 // 12 direct + 2 through the single-indirect block
	if err := fs.WriteFile("/bm", bytes.Repeat([]byte{7}, nblocks*bs), 0o644); err != nil {
		t.Fatal(err)
	}
	in, err := lookupPath(fs.f, fs.partOffset, fs.sb, "/bm")
	if err != nil {
		t.Fatal(err)
	}
	leaves, err := in.extents(fs.f, fs.partOffset, fs.sb)
	if err != nil {
		t.Fatal(err)
	}
	var data []uint64
	for _, l := range leaves {
		for i := uint64(0); i < uint64(l.Count); i++ {
			data = append(data, l.PhysBlock+i)
		}
	}
	if len(data) != nblocks {
		t.Fatalf("got %d data blocks, want %d", len(data), nblocks)
	}
	ind, err := allocBlocks(fs.f, fs.partOffset, fs.sb, 1)
	if err != nil {
		t.Fatal(err)
	}

	// Rewrite the inode as a block map.
	le := binary.LittleEndian
	for i := range in.raw[inodeOffBlock : inodeOffBlock+60] {
		in.raw[inodeOffBlock+i] = 0
	}
	le.PutUint32(in.raw[inodeOffFlags:], le.Uint32(in.raw[inodeOffFlags:])&^InodeFlagExtents)
	for i := 0; i < 12; i++ {
		le.PutUint32(in.raw[inodeOffBlock+i*4:], uint32(data[i]))
	}
	le.PutUint32(in.raw[inodeOffBlock+12*4:], uint32(ind[0]))
	indBlk := make([]byte, bs)
	le.PutUint32(indBlk[0:], uint32(data[12]))
	le.PutUint32(indBlk[4:], uint32(data[13]))
	if _, err := fs.f.WriteAt(indBlk, fs.partOffset+int64(ind[0])*int64(bs)); err != nil {
		t.Fatal(err)
	}
	if err := writeInode(fs.f, fs.partOffset, fs.sb, in); err != nil {
		t.Fatal(err)
	}

	if got := freeBlocksFromBitmaps(t, fs); got != base-nblocks-1 {
		t.Fatalf("setup: free = %d, want %d", got, base-nblocks-1)
	}
	if err := fs.DeleteFile("/bm"); err != nil {
		t.Fatal(err)
	}
	if got := freeBlocksFromBitmaps(t, fs); got != base {
		t.Fatalf("after delete: free = %d, want %d (leaked %d blocks)", got, base, int64(base)-int64(got))
	}
}
