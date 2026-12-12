// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// FuzzHostileDirWritePath points a directory's leaf extent at an arbitrary
// block and drives the read AND write paths through it. The image sits inside a
// larger file whose tail (the "neighbouring partition") is filled with a
// sentinel: whatever the pointer says, the tail must come back byte for byte,
// and nothing may panic. The committed corpus (testdata/fuzz) holds the
// pointers that reached the tail before the bound existed.
func FuzzHostileDirWritePath(f *testing.F) {
	f.Add(uint64(1024), uint16(1), byte(0))    // first block past the fs
	f.Add(uint64(1025), uint16(1), byte(1))    // inside the tail
	f.Add(uint64(1000), uint16(64), byte(2))   // run straddling the end
	f.Add(uint64(1<<47+5), uint16(1), byte(3)) // 48-bit pointer
	f.Add(^uint64(0), uint16(0xFFFF), byte(4)) // wraps when summed
	f.Add(uint64(0), uint16(1), byte(5))       // superblock area
	f.Fuzz(func(t *testing.T, phys uint64, count uint16, op byte) {
		path := filepath.Join(t.TempDir(), "fuzz.img")
		const fsBytes = 4 << 20
		fsi, err := Format(path, fsBytes, FormatConfig{})
		if err != nil {
			t.Fatal(err)
		}
		fs := fsi.(*ext4FS)
		defer fs.Close()
		if err := fs.MkDir("/d", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := fs.WriteFile("/d/a", []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		tail := bytes.Repeat([]byte{0xAA}, 1<<20)
		// Every tail block parses as an empty directory block.
		bs := int(fs.sb.BlockSize)
		for off := 0; off < len(tail); off += bs {
			binary.LittleEndian.PutUint32(tail[off:], 0)
			binary.LittleEndian.PutUint16(tail[off+4:], uint16(bs))
			for i := off + 6; i < off+bs; i++ {
				tail[i] = 0xAA
			}
		}
		if _, err := fs.f.WriteAt(tail, fsBytes); err != nil {
			t.Fatal(err)
		}
		in, err := lookupPath(fs.f, fs.partOffset, fs.sb, "/d")
		if err != nil {
			t.Fatal(err)
		}
		le := binary.LittleEndian
		leaf := inodeOffBlock + 12
		le.PutUint16(in.raw[leaf+4:], count)
		le.PutUint16(in.raw[leaf+6:], uint16(phys>>32))
		le.PutUint32(in.raw[leaf+8:], uint32(phys))
		if err := writeInode(fs.f, fs.partOffset, fs.sb, in); err != nil {
			t.Fatal(err)
		}

		_, _ = fs.ListDir("/d")
		switch op % 5 {
		case 0:
			_ = fs.WriteFile("/d/b", []byte("y"), 0o644)
		case 1:
			_ = fs.DeleteFile("/d/a")
		case 2:
			_ = fs.MkDir("/d/s", 0o755)
		case 3:
			_ = fs.Rename("/d/a", "/d/c")
		case 4:
			_ = fs.DeleteDir("/d")
		}

		got := make([]byte, len(tail))
		if _, err := fs.f.ReadAt(got, fsBytes); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, tail) {
			t.Fatalf("bytes past the filesystem were modified (phys=%d count=%d op=%d)", phys, count, op)
		}
		if st, err := os.Stat(path); err != nil || st.Size() != fsBytes+int64(len(tail)) {
			t.Fatalf("image size changed: %v %v", st, err)
		}
	})
}
