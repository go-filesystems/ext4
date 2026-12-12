// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-volumes/safeio"
)

// A filesystem inside a partition must be bounded by that partition, not by the
// rest of the disk: with a second partition behind it, a blocks_count that
// reaches into the second partition fits the disk but must still be refused
// (review of #61).
func TestAuditBlocksCountBoundedByPartition(t *testing.T) {
	dir := t.TempDir()
	fsPath := filepath.Join(dir, "fs.img")
	fsi, err := Format(fsPath, 4096*4096, FormatConfig{})
	if err != nil {
		t.Fatal(err)
	}
	fsi.Close()
	fsImg, err := os.ReadFile(fsPath)
	if err != nil {
		t.Fatal(err)
	}
	const sector = 512
	const startLBA = 2048
	partSectors := uint32(len(fsImg) / sector)

	build := func(doubled bool) string {
		img := append([]byte(nil), fsImg...)
		if doubled {
			binary.LittleEndian.PutUint32(img[1024+4:], binary.LittleEndian.Uint32(img[1024+4:])*2)
		}
		disk := make([]byte, startLBA*sector+2*len(fsImg))
		copy(disk[startLBA*sector:], img)
		entry := func(slot int, start, count uint32) {
			e := disk[446+16*slot : 446+16*slot+16]
			e[4] = 0x83
			binary.LittleEndian.PutUint32(e[8:], start)
			binary.LittleEndian.PutUint32(e[12:], count)
		}
		entry(0, startLBA, partSectors)
		entry(1, startLBA+partSectors, partSectors)
		disk[510], disk[511] = 0x55, 0xAA
		p := filepath.Join(dir, "disk.img")
		if err := os.WriteFile(p, disk, 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	good, err := Open(build(false), 0)
	if err != nil {
		t.Fatalf("Open of an honest partition: %v", err)
	}
	good.Close()

	if _, err := Open(build(true), 0); !errors.Is(err, safeio.ErrOutOfBounds) {
		t.Fatalf("Open with blocks_count reaching the next partition = %v, want ErrOutOfBounds", err)
	}
}
