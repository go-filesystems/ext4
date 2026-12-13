package filesystem_ext4

import (
	"errors"
	"fmt"
	"strings"
)

// Feature gating. Reference: the ext4 Disk Layout, "Super Block" tables for
// s_feature_compat / s_feature_incompat / s_feature_ro_compat, and the kernel's
// ext4_feature_set_ok(): an unknown INCOMPAT bit forbids any use of the
// filesystem, an unknown RO_COMPAT bit forbids writing it, an unknown COMPAT
// bit is ignorable.
const (
	featIncompatCompression = 0x0001
	featIncompatRecover     = 0x0004 // needs_recovery: journal not replayed
	featIncompatJournalDev  = 0x0008
	featIncompatMetaBg      = 0x0010
	featIncompatMMP         = 0x0100
	featIncompatEAInode     = 0x0400
	featIncompatDirdata     = 0x1000
	featIncompatLargedir    = 0x4000
	featIncompatEncrypt     = 0x10000
	featIncompatCasefold    = 0x20000

	featROCompatBtreeDir  = 0x0004
	featROCompatHugeFile  = 0x0008
	featROCompatDirNlink  = 0x0020
	featROCompatExtraSize = 0x0040
)

// Incompat bits the reader decodes correctly (names and data are returned as
// stored: encrypt and casefold are readable as ciphertext / unfolded names).
const readableIncompat = FeatIncompatFiletype | featIncompatRecover | FeatIncompatExtents |
	FeatIncompat64bit | featIncompatMMP | FeatIncompatFlexBg | featIncompatEAInode |
	FeatIncompatCsumSeed | featIncompatLargedir | FeatIncompatInlineData |
	featIncompatEncrypt | featIncompatCasefold

// Bits the writer maintains correctly. needs_recovery, meta_bg, encrypt,
// casefold, mmp, ea_inode and largedir are not among them. inline_data is: the
// writer never creates inline files and leaves existing ones untouched (a
// delete frees no blocks for them).
const writableIncompat = FeatIncompatFiletype | FeatIncompatExtents | FeatIncompat64bit |
	FeatIncompatFlexBg | FeatIncompatCsumSeed | FeatIncompatInlineData

const writableROCompat = FeatROCompatSparseSuper | FeatROCompatLargeFile | FeatROCompatGdtCsum |
	FeatROCompatMetadataCsum | featROCompatBtreeDir | featROCompatHugeFile |
	featROCompatDirNlink | featROCompatExtraSize

// ErrUnsupportedFeature is wrapped by the error returned for a feature the
// package cannot honour: at open for an incompat feature the reader does not
// decode, at write time for one the writer does not maintain.
var ErrUnsupportedFeature = errors.New("ext4: unsupported filesystem feature")

// MaxNameLen is the longest directory entry name ext4 can store (EXT4_NAME_LEN).
const MaxNameLen = 255

// ErrNameTooLong is returned for a name longer than MaxNameLen bytes
// (ENAMETOOLONG); nothing is written.
var ErrNameTooLong = errors.New("ext4: file name too long")

var incompatNames = map[uint32]string{
	featIncompatCompression: "compression", featIncompatRecover: "needs_recovery",
	featIncompatJournalDev: "journal_dev", featIncompatMetaBg: "meta_bg",
	featIncompatMMP: "mmp", featIncompatEAInode: "ea_inode", featIncompatDirdata: "dirdata",
	featIncompatLargedir: "largedir", FeatIncompatInlineData: "inline_data",
	featIncompatEncrypt: "encrypt", featIncompatCasefold: "casefold",
}

var roCompatNames = map[uint32]string{
	0x0080: "has_snapshot", 0x0100: "quota", 0x0200: "bigalloc", 0x0800: "replica",
	0x1000: "read-only", 0x2000: "project", 0x8000: "verity", 0x10000: "orphan_present",
}

func featureList(bits uint32, names map[uint32]string) string {
	var out []string
	for b := uint32(1); b != 0; b <<= 1 {
		if bits&b == 0 {
			continue
		}
		if n, ok := names[b]; ok {
			out = append(out, n)
		} else {
			out = append(out, fmt.Sprintf("0x%x", b))
		}
	}
	return strings.Join(out, ",")
}

// checkReadable refuses a superblock whose incompat features change the layout
// in ways the reader does not decode (it would return garbage, not an error).
func (sb *superblock) checkReadable() error {
	if bad := sb.FeatureIncompat &^ readableIncompat; bad != 0 {
		return fmt.Errorf("%w: incompat %s", ErrUnsupportedFeature, featureList(bad, incompatNames))
	}
	return nil
}

// checkWritable reports the features that make a write unsafe, or nil.
func (sb *superblock) checkWritable() error {
	var parts []string
	if bad := sb.FeatureIncompat &^ writableIncompat; bad != 0 {
		parts = append(parts, "incompat "+featureList(bad, incompatNames))
	}
	if bad := sb.FeatureROCompat &^ writableROCompat; bad != 0 {
		parts = append(parts, "ro_compat "+featureList(bad, roCompatNames))
	}
	if len(parts) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %s (filesystem is read-only to this package)", ErrUnsupportedFeature, strings.Join(parts, "; "))
}

// readOnlyDevice makes every mutation fail with err; reads pass through.
type readOnlyDevice struct {
	blockDevice
	err error
}

func (d *readOnlyDevice) WriteAt([]byte, int64) (int, error) { return 0, d.err }
func (d *readOnlyDevice) Truncate(int64) error               { return d.err }
