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

// blocks_count is the bound every block number is checked against: an image
// that declares zero blocks, or more than the device holds, is refused at open
// (review of #61: both would switch the bound off or widen it past the volume).
func TestAuditBlocksCountSanity(t *testing.T) {
	for _, tc := range []struct {
		name string
		set  func(img []byte)
	}{
		{"zero", func(img []byte) {
			binary.LittleEndian.PutUint32(img[1024+4:], 0)
			binary.LittleEndian.PutUint32(img[1024+0x150:], 0)
		}},
		{"larger than the device", func(img []byte) {
			binary.LittleEndian.PutUint32(img[1024+4:], binary.LittleEndian.Uint32(img[1024+4:])*2)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "f.img")
			fsi, err := Format(path, 4096*4096, FormatConfig{})
			if err != nil {
				t.Fatal(err)
			}
			fsi.Close()
			img, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			tc.set(img)
			if err := os.WriteFile(path, img, 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Open(path, -1); !errors.Is(err, safeio.ErrOutOfBounds) {
				t.Fatalf("Open = %v, want ErrOutOfBounds", err)
			}
		})
	}
}
