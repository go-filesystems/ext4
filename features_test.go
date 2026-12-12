// SPDX-License-Identifier: BSD-3-Clause

package filesystem_ext4

import (
	"bytes"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// patchFeatures rewrites the feature words of a formatted image (no
// metadata_csum, so the superblock has no checksum to fix).
func patchFeatures(t *testing.T, incompat, rocompat uint32) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "f.img")
	fsi, err := Format(path, 4096*4096, FormatConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := fsi.WriteFile("/hello", []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	fsi.Close()
	img, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	le := binary.LittleEndian
	le.PutUint32(img[1024+96:], le.Uint32(img[1024+96:])|incompat)
	le.PutUint32(img[1024+100:], le.Uint32(img[1024+100:])|rocompat)
	if err := os.WriteFile(path, img, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// An incompat feature the reader cannot decode is refused at open; one the
// writer does not maintain leaves the image readable and every write refused,
// with the image bytes untouched. (Audit 2026-12-11: no feature gating.)
func TestAuditFeatureGating(t *testing.T) {
	for _, tc := range []struct {
		name      string
		incompat  uint32
		rocompat  uint32
		openFails bool
	}{
		{"meta_bg", featIncompatMetaBg, 0, true},
		{"compression", featIncompatCompression, 0, true},
		{"unknown incompat bit", 0x40000, 0, true},
		{"encrypt", featIncompatEncrypt, 0, false},
		{"casefold", featIncompatCasefold, 0, false},
		{"needs_recovery", featIncompatRecover, 0, false},
		{"bigalloc", 0, 0x200, false},
		{"unknown ro_compat bit", 0, 0x40000, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := patchFeatures(t, tc.incompat, tc.rocompat)
			before, _ := os.ReadFile(path)
			fsi, err := Open(path, -1)
			if tc.openFails {
				if !errors.Is(err, ErrUnsupportedFeature) {
					t.Fatalf("Open = %v, want ErrUnsupportedFeature", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got, err := fsi.ReadFile("/hello"); err != nil || string(got) != "hi" {
				t.Fatalf("read = %q, %v", got, err)
			}
			if err := fsi.WriteFile("/new", []byte("x"), 0o644); !errors.Is(err, ErrUnsupportedFeature) {
				t.Fatalf("WriteFile = %v, want ErrUnsupportedFeature", err)
			}
			if err := fsi.MkDir("/dir", 0o755); !errors.Is(err, ErrUnsupportedFeature) {
				t.Fatalf("MkDir = %v, want ErrUnsupportedFeature", err)
			}
			if err := fsi.DeleteFile("/hello"); !errors.Is(err, ErrUnsupportedFeature) {
				t.Fatalf("DeleteFile = %v, want ErrUnsupportedFeature", err)
			}
			fsi.Close()
			after, _ := os.ReadFile(path)
			if !bytes.Equal(before, after) {
				t.Fatal("image modified despite refusal")
			}
		})
	}
}

// Every feature the writer maintains stays writable.
func TestAuditFeatureGatingWritableSet(t *testing.T) {
	sb := &superblock{FeatureIncompat: writableIncompat, FeatureROCompat: writableROCompat}
	if err := sb.checkWritable(); err != nil {
		t.Fatal(err)
	}
	if err := sb.checkReadable(); err != nil {
		t.Fatal(err)
	}
}

// A name over 255 bytes is refused, not stored truncated, and nothing leaks:
// the free counts and the image are unchanged. (Issue #56.)
func TestAuditNameTooLong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.img")
	fsi, err := Format(path, 4096*4096, FormatConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer fsi.Close()
	fs := fsi.(*ext4FS)
	long := string(bytes.Repeat([]byte("a"), MaxNameLen+1))
	ok := string(bytes.Repeat([]byte("b"), MaxNameLen))
	if err := fs.WriteFile("/"+ok, []byte("x"), 0o644); err != nil {
		t.Fatalf("255-byte name refused: %v", err)
	}
	freeB, freeI := fs.sb.FreeBlocksCount, fs.sb.FreeInodesCount
	for name, op := range map[string]func() error{
		"WriteFile": func() error { return fs.WriteFile("/"+long, []byte("x"), 0o644) },
		"MkDir":     func() error { return fs.MkDir("/"+long, 0o755) },
		"Rename":    func() error { return fs.Rename("/"+ok, "/"+long) },
	} {
		if err := op(); !errors.Is(err, ErrNameTooLong) {
			t.Fatalf("%s = %v, want ErrNameTooLong", name, err)
		}
	}
	if fs.sb.FreeBlocksCount != freeB || fs.sb.FreeInodesCount != freeI {
		t.Fatalf("leak: blocks %d->%d inodes %d->%d", freeB, fs.sb.FreeBlocksCount, freeI, fs.sb.FreeInodesCount)
	}
	ents, err := fs.ListDir("/")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if n := e.Name(); n != ok && n != "." && n != ".." && n != "lost+found" {
			t.Fatalf("unexpected entry %q", n)
		}
	}
}

// addDirEntry itself refuses an over-long name (second layer, for callers that
// do not go through lookupParent).
func TestAuditAddDirEntryNameTooLong(t *testing.T) {
	path := filepath.Join(t.TempDir(), "n.img")
	fsi, err := Format(path, 4096*4096, FormatConfig{})
	if err != nil {
		t.Fatal(err)
	}
	defer fsi.Close()
	fs := fsi.(*ext4FS)
	root, err := readInode(fs.f, fs.partOffset, fs.sb, RootIno)
	if err != nil {
		t.Fatal(err)
	}
	name := string(bytes.Repeat([]byte("c"), MaxNameLen+1))
	if err := addDirEntry(fs.f, fs.partOffset, fs.sb, root, 12, name, FtRegFile); !errors.Is(err, ErrNameTooLong) {
		t.Fatalf("addDirEntry = %v, want ErrNameTooLong", err)
	}
}
