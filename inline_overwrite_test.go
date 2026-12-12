package filesystem_ext4

import (
	"encoding/binary"
	"testing"
)

// An inline-data inode that is given an extent tree (a rewrite whose data no
// longer lives in the inode) must stop claiming INLINE_DATA_FL, or readers keep
// treating the new extent header in i_block as inline file content.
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
