package filesystem_ext4

import (
	"encoding/binary"
	"testing"
)

// An inline-data inode that is given an extent tree (a rewrite whose data no
// longer lives in the inode) must stop claiming INLINE_DATA_FL, or readers keep
// treating the new extent header in i_block as inline file content.
func TestAuditWriteExtentTreeDepthOneClearsInlineFlag(t *testing.T) {
	fs, cleanup := NewTempFS(t)
	defer cleanup()
	in := &inode{raw: make([]byte, 256), num: 12}
	binary.LittleEndian.PutUint32(in.raw[inodeOffFlags:], InodeFlagInlineData)
	var exts []extentLeaf
	for i := uint32(0); i < 5; i++ {
		exts = append(exts, extentLeaf{LogBlock: i * 2, PhysBlock: uint64(3000 + i*2), Count: 1})
	}
	if err := writeExtentTree(fs.f, fs.partOffset, fs.sb, in, exts); err != nil {
		t.Fatal(err)
	}
	flags := binary.LittleEndian.Uint32(in.raw[inodeOffFlags:])
	if flags&InodeFlagInlineData != 0 || flags&InodeFlagExtents == 0 {
		t.Fatalf("flags %#x: want EXTENTS_FL set and INLINE_DATA_FL clear", flags)
	}
}

func TestAuditSetInlineExtentsClearsInlineFlag(t *testing.T) {
	in := &inode{raw: make([]byte, 256), num: 12}
	binary.LittleEndian.PutUint32(in.raw[inodeOffFlags:], InodeFlagInlineData)
	if err := in.setInlineExtents([]extentLeaf{{LogBlock: 0, PhysBlock: 100, Count: 1}}); err != nil {
		t.Fatal(err)
	}
	flags := binary.LittleEndian.Uint32(in.raw[inodeOffFlags:])
	if flags&InodeFlagInlineData != 0 {
		t.Fatalf("flags %#x still carry INLINE_DATA_FL", flags)
	}
	if flags&InodeFlagExtents == 0 {
		t.Fatalf("flags %#x lack EXTENTS_FL", flags)
	}
}
