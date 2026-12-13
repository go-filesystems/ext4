package filesystem_ext4

import (
	"bytes"
	"encoding/binary"
	"path/filepath"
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

// End to end: overwrite an inline file with data that lands in more than four
// extents (free space fragmented first). The file must read back intact, no
// longer be inline, and must not keep a stale in-inode system.data xattr.
func TestAuditOverwriteInlineFileWithFragmentedData(t *testing.T) {
	dir := fixtureDir(t)
	fsIfc, err := Open(filepath.Join(dir, "ext4_4k.img"), -1)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer fsIfc.Close()
	fs := fsIfc.(*ext4FS)
	rw := getRW(fs)

	in, err := lookupPath(rw, fs.partOffset, fs.sb, "/small_inline.txt")
	if err != nil {
		t.Fatalf("lookupPath: %v", err)
	}
	if !in.isInline() {
		t.Skip("fixture inode does not use inline data")
	}

	// Fragment free space: take every free block, then give every other one of
	// the first 40 back, so no run of free blocks is longer than one.
	var blocks []uint64
	for {
		got, err := allocBlocks(rw, fs.partOffset, fs.sb, 1)
		if err != nil {
			break
		}
		blocks = append(blocks, got...)
	}
	if len(blocks) < 40 {
		t.Fatalf("only %d free blocks to fragment", len(blocks))
	}
	blocks = blocks[:40]
	for i := 0; i < len(blocks); i += 2 {
		if err := freeBlock(rw, fs.partOffset, fs.sb, blocks[i]); err != nil {
			t.Fatalf("freeBlock: %v", err)
		}
	}

	bs := int(fs.sb.BlockSize)
	data := detFile(7, 12*bs)
	if err := fs.WriteFile("/small_inline.txt", data, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	got, err := fs.ReadFile("/small_inline.txt")
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	if !bytes.Equal(got, data) {
		t.Fatalf("read back %d bytes, differs from the %d written", len(got), len(data))
	}
	in2, err := lookupPath(rw, fs.partOffset, fs.sb, "/small_inline.txt")
	if err != nil {
		t.Fatalf("lookupPath after: %v", err)
	}
	if in2.isInline() {
		t.Fatal("inode still claims INLINE_DATA_FL after the overwrite")
	}
	exts, err := in2.extents(rw, fs.partOffset, fs.sb)
	if err != nil {
		t.Fatalf("extents: %v", err)
	}
	if len(exts) <= 4 {
		t.Skipf("allocator produced %d extents; fragmented path not exercised", len(exts))
	}
	if v, ok, err := in2.systemDataValue(rw, fs.partOffset, fs.sb); err == nil && ok && len(v) != 0 {
		t.Fatalf("stale system.data xattr of %d bytes left on the inode", len(v))
	}
}

// dropInlineSystemData removes only the system.data entry: a following
// attribute is shifted up and still readable, the old value is zeroed.
func TestAuditDropInlineSystemDataKeepsOtherEntries(t *testing.T) {
	le := binary.LittleEndian
	raw := make([]byte, 512)
	le.PutUint16(raw[128:], 32) // i_extra_isize
	le.PutUint32(raw[inodeOffFlags:], InodeFlagInlineData)
	hdr := 128 + 32
	le.PutUint32(raw[hdr:], xattrInodeMagic)
	base := hdr + 4
	// Entry 1: system.data (index 7), value at base+200, 8 bytes.
	raw[base], raw[base+1] = 4, xattrIndexSystem
	le.PutUint16(raw[base+2:], 200)
	le.PutUint32(raw[base+8:], 8)
	copy(raw[base+16:], "data")
	copy(raw[base+200:], "XXXXXXXX")
	// Entry 2: user.a (index 1), value at base+210, 4 bytes.
	e2 := base + 20
	raw[e2], raw[e2+1] = 1, 1
	le.PutUint16(raw[e2+2:], 210)
	le.PutUint32(raw[e2+8:], 4)
	copy(raw[e2+16:], "a")
	copy(raw[base+210:], "YYYY")

	// Not inline: a populated table must be left untouched.
	plain := append([]byte(nil), raw...)
	le.PutUint32(plain[inodeOffFlags:], 0)
	plainBefore := append([]byte(nil), plain...)
	(&inode{raw: plain, num: 12}).dropInlineSystemData()
	if !bytes.Equal(plainBefore, plain) {
		t.Fatal("dropInlineSystemData modified a non-inline inode")
	}

	// Inline but the in-inode area has no xattr magic: not a table, untouched.
	nomagic := append([]byte(nil), raw...)
	le.PutUint32(nomagic[hdr:], 0)
	nomagicBefore := append([]byte(nil), nomagic...)
	(&inode{raw: nomagic, num: 12}).dropInlineSystemData()
	if !bytes.Equal(nomagicBefore, nomagic) {
		t.Fatal("dropInlineSystemData modified an area without the xattr magic")
	}
	// An inode too short to hold the area must not panic or change.
	short := append([]byte(nil), raw[:hdr+2]...)
	shortBefore := append([]byte(nil), short...)
	(&inode{raw: short, num: 12}).dropInlineSystemData()
	if !bytes.Equal(shortBefore, short) {
		t.Fatal("dropInlineSystemData modified a truncated inode")
	}

	// A system.data-looking entry placed after the table terminator is not part
	// of the table and must not be touched.
	term := make([]byte, 512)
	le.PutUint16(term[128:], 32)
	le.PutUint32(term[inodeOffFlags:], InodeFlagInlineData)
	le.PutUint32(term[hdr:], xattrInodeMagic)
	term[base], term[base+1] = 1, 1 // user.a
	le.PutUint16(term[base+2:], 210)
	le.PutUint32(term[base+8:], 4)
	copy(term[base+16:], "a")
	// terminator at base+20 (zeroes), then a stray system.data entry.
	s := base + 36 // one empty 16-byte entry after the terminator start
	term[s], term[s+1] = 4, xattrIndexSystem
	le.PutUint16(term[s+2:], 200)
	le.PutUint32(term[s+8:], 8)
	copy(term[s+16:], "data")
	copy(term[base+200:], "ZZZZZZZZ")
	termBefore := append([]byte(nil), term...)
	(&inode{raw: term, num: 12}).dropInlineSystemData()
	if !bytes.Equal(termBefore, term) {
		t.Fatal("dropInlineSystemData read past the entry-table terminator")
	}

	// A system.data entry cut off by the end of the inode (header, then name)
	// must be left alone and must not panic.
	for _, cut := range []int{base + 8, base + 16, base + 18} {
		trunc := append([]byte(nil), raw[:cut]...)
		truncBefore := append([]byte(nil), trunc...)
		(&inode{raw: trunc, num: 12}).dropInlineSystemData()
		if !bytes.Equal(truncBefore, trunc) {
			t.Fatalf("dropInlineSystemData modified an inode cut at %d", cut)
		}
	}

	in := &inode{raw: raw, num: 12}
	in.dropInlineSystemData()

	if _, found, _ := findSystemDataXattr(raw, base, base); found {
		t.Fatal("system.data still present")
	}
	if raw[base] != 1 || raw[base+1] != 1 || string(raw[base+16:base+17]) != "a" {
		t.Fatalf("second entry was not shifted up: % x", raw[base:base+24])
	}
	if string(raw[base+210:base+214]) != "YYYY" {
		t.Fatal("the other attribute's value was disturbed")
	}
	if string(raw[base+200:base+208]) == "XXXXXXXX" {
		t.Fatal("old system.data value not zeroed")
	}
	if raw[base+20] != 0 || raw[base+21] != 0 {
		t.Fatal("entry table not re-terminated")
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
