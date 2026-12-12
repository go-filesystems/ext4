// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-volumes/safeio"
)

// A sidecar-journal payload that starts inside the filesystem but runs past its
// last block is refused, and nothing is written (review of #61).
func TestAuditJournalReplayRunPastEnd(t *testing.T) {
	le := binary.LittleEndian
	payload := make([]byte, 2048) // two 1 KiB blocks starting at block 7 of 8
	for i := range payload {
		payload[i] = 0xEE
	}
	var b []byte
	b = le.AppendUint32(b, journalMagic)
	b = le.AppendUint64(b, 7)
	b = le.AppendUint32(b, 1)
	b = le.AppendUint64(b, 7)
	b = le.AppendUint32(b, uint32(len(payload)))
	b = append(b, payload...)
	crc := crc32.Update(0, castagnoli, b)
	b = le.AppendUint32(b, commitMagic)
	b = le.AppendUint64(b, 7)
	b = le.AppendUint32(b, crc)
	p := filepath.Join(t.TempDir(), "img.journal")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(p, os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img := &memFile{buf: make([]byte, 16*1024)}
	j := &Journal{js: f, enabled: true, f: img, blockSize: 1024, sb: &superblock{BlocksCount: 8, BlockSize: 1024}}
	if err := j.ReplayOnOpen(); !errors.Is(err, safeio.ErrOutOfBounds) {
		t.Fatalf("ReplayOnOpen = %v, want ErrOutOfBounds", err)
	}
	for i, c := range img.buf {
		if c != 0 {
			t.Fatalf("byte %d written (%#x) by a refused replay", i, c)
		}
	}
}
