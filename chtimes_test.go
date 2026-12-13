// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"testing"
	"time"
)

// Chtimes keeps nanoseconds and post-2038 / pre-1970 dates on inodes that
// announce the _extra words (audit 2026-12-11: they were truncated to uint32
// seconds). Times() is the reader of record.
func TestAuditChtimesRoundTrip(t *testing.T) {
	fs, cleanup := NewTempFS(t)
	defer cleanup()
	if err := fs.WriteFile("/t", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Format leaves i_extra_isize at 0 (no _extra words announced): announce
	// them, as a kernel-made inode does.
	in, err := lookupPath(fs.f, fs.partOffset, fs.sb, "/t")
	if err != nil {
		t.Fatal(err)
	}
	in.raw[inodeOffExtraIsize] = 32
	if err := writeInode(fs.f, fs.partOffset, fs.sb, in); err != nil {
		t.Fatal(err)
	}
	for _, want := range []time.Time{
		time.Unix(1_700_000_000, 123_456_789),
		time.Unix(4_000_000_000, 5), // past 2038
		time.Unix(-86_400, 999),     // before 1970
	} {
		if err := fs.Chtimes("/t", want, want); err != nil {
			t.Fatal(err)
		}
		ft, err := fs.Times("/t")
		if err != nil {
			t.Fatal(err)
		}
		a, aok := ft.Atime.Get()
		m, mok := ft.Mtime.Get()
		if !aok || !mok || !a.Equal(want) || !m.Equal(want) {
			t.Fatalf("Times = %v / %v, want %v", a, m, want)
		}
	}
}
