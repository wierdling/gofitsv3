package asdfio

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func copyFixtureForEdit(t *testing.T) string {
	t.Helper()
	src := filepath.Join("..", "..", "TestImages", "Roman", romanFixture)
	in, err := os.Open(src)
	if err != nil {
		if isMissing(src) {
			t.Skipf("real Roman fixture unavailable: %v", err)
		}
		t.Fatal(err)
	}
	defer in.Close()
	dst := filepath.Join(t.TempDir(), "copy_cal.asdf")
	out, err := os.Create(dst)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	return dst
}

// A block's checksum is verified on its first read through a document and not
// again; a corrupt block always fails its first read. The pixel index drops
// the YAML tree and shares the verified record.
func TestBlockChecksumVerifiedOncePerDocument(t *testing.T) {
	path := copyFixtureForEdit(t)
	d, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	block := d.Arrays["err"].Block
	if checksumAbsent(block.Checksum[:]) {
		t.Skip("fixture block has no checksum")
	}
	index := d.PixelIndex()
	if index.Root != nil || index.Model != nil {
		t.Fatal("pixel index kept the YAML tree")
	}
	want, _, err := d.ReadArray("err")
	if err != nil {
		t.Fatalf("first read: %v", err)
	}
	if !d.verified.has(block.Index) || !index.verified.has(block.Index) {
		t.Fatal("verified block not recorded for the document and its pixel index")
	}
	got, _, err := index.ReadArray("err")
	if err != nil {
		t.Fatalf("pixel index read: %v", err)
	}
	for i := range want {
		if got[i] != want[i] && !(got[i] != got[i] && want[i] != want[i]) {
			t.Fatalf("pixel index read differs at %d: %v vs %v", i, got[i], want[i])
		}
	}

	// Replace the last stored byte of the block: the lz4 stream may still
	// decode, but the stored bytes no longer match the checksum.
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	last := block.PayloadOffset + block.Size - 1
	var b [1]byte
	if _, err := f.ReadAt(b[:], last); err != nil {
		t.Fatal(err)
	}
	b[0] ^= 0x01
	if _, err := f.WriteAt(b[:], last); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}

	fresh, err := Open(path)
	if err != nil {
		t.Fatalf("Open corrupted copy: %v", err)
	}
	if _, _, err := fresh.ReadArray("err"); err == nil {
		t.Fatal("corrupt block passed its first read")
	} else if !strings.Contains(err.Error(), "checksum") && !strings.Contains(err.Error(), "lz4") {
		t.Fatalf("corrupt block failed with an unexpected error: %v", err)
	}
	if fresh.verified.has(block.Index) {
		t.Fatal("failed block recorded as verified")
	}
	// A second read of the failing block fails again.
	if _, _, err := fresh.ReadArray("err"); err == nil {
		t.Fatal("corrupt block passed its second read")
	}
}

func TestParseRejectsInvalidYAMLHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bad.asdf")
	content := "#ASDF 1.0.0\n#ASDF_STANDARD 1.6.0\n%YAML 1.1\n--- !core/asdf-1.1.0\nkey: [unclosed\n...\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Open(path); err == nil || !strings.Contains(err.Error(), "invalid ASDF YAML header") {
		t.Fatalf("Open = %v, want an invalid ASDF YAML header error", err)
	}
}
