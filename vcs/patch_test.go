package vcs_test

import (
	"fmt"
	"os/exec"
	"strings"
	"testing"

	"github.com/frinfo702/rexdiff/vcs"
)

// TestParsePatch reads the output of git show and git diff, with colours,
// and checks that the files have their whole old and new content.
func TestParsePatch(t *testing.T) {
	r, dir := newRepo(t)
	var long strings.Builder
	for i := range 40 {
		fmt.Fprintf(&long, "line %d\n", i)
	}
	oldLong := long.String()
	newLong := strings.Replace(oldLong, "line 20\n", "line twenty\n", 1)
	write(t, dir, "long.txt", oldLong)
	write(t, dir, "gone.txt", "bye\n")
	write(t, dir, "move.txt", oldLong)
	write(t, dir, "bin", "\x00\x01")
	write(t, dir, "eol.txt", "a\nb")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "base")
	write(t, dir, "long.txt", newLong)
	write(t, dir, "eol.txt", "a\nc\n")
	write(t, dir, "bin", "\x00\x02")
	write(t, dir, "added file.txt", "hi\n")
	git(t, dir, "rm", "-q", "gone.txt")
	git(t, dir, "mv", "move.txt", "moved.txt")
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "change")

	out, err := exec.Command("git", "-C", dir, "show", "--color=always", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	files, err := r.ParsePatch(t.Context(), string(out))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]vcs.File{}
	for _, f := range files {
		got[f.Path] = f
	}
	want := []vcs.File{
		{Path: "added file.txt", Status: vcs.StatusAdded, New: "hi\n"},
		{Path: "bin", Status: vcs.StatusModified, Binary: true},
		{Path: "eol.txt", Status: vcs.StatusModified, Old: "a\nb", New: "a\nc\n"},
		{Path: "gone.txt", Status: vcs.StatusDeleted, Old: "bye\n"},
		{Path: "long.txt", Status: vcs.StatusModified, Old: oldLong, New: newLong},
		{Path: "moved.txt", From: "move.txt", Status: vcs.StatusRenamed}, // no index line names the content
	}
	if len(files) != len(want) {
		t.Errorf("got %d files, want %d: %+v", len(files), len(want), files)
	}
	for _, w := range want {
		if g := got[w.Path]; g != w {
			t.Errorf("%s:\ngot  %+v\nwant %+v", w.Path, g, w)
		}
	}

	// A patch with no blobs in the repository keeps the line numbers
	// with blank lines.
	files, err = r.ParsePatch(t.Context(), "--- x.txt\t2026-01-01\n+++ x.txt\t2026-01-02\n@@ -3,2 +3,2 @@\n c\n-d\n+e\n")
	if err != nil {
		t.Fatal(err)
	}
	w := vcs.File{Path: "x.txt", Status: vcs.StatusModified, Old: "\n\nc\nd\n", New: "\n\nc\ne\n"}
	if len(files) != 1 || files[0] != w {
		t.Errorf("got %+v, want %+v", files, w)
	}

	// The combined diff of a merge has no two sides, so it is skipped.
	merge := "commit abc\nMerge: a b\n\ndiff --cc f.txt\nindex 1111111,2222222..3333333\n" +
		"--- a/f.txt\n+++ b/f.txt\n@@@ -1,1 -1,1 +1,1 @@@\n- x\n -y\n++z\n"
	if files, err = r.ParsePatch(t.Context(), merge); err != nil || len(files) != 0 {
		t.Errorf("merge: got %+v, %v, want no files", files, err)
	}

	// A path that is in the patch twice, as in git log -p, keeps its first
	// copy: the newest change.
	twice := "--- x.txt\n+++ x.txt\n@@ -1 +1 @@\n-b\n+c\n--- x.txt\n+++ x.txt\n@@ -1 +1 @@\n-a\n+b\n"
	files, err = r.ParsePatch(t.Context(), twice)
	w = vcs.File{Path: "x.txt", Status: vcs.StatusModified, Old: "b\n", New: "c\n"}
	if err != nil || len(files) != 1 || files[0] != w {
		t.Errorf("twice: got %+v, %v, want %+v", files, err, w)
	}

	// With diff.noprefix, a top-level directory of one letter keeps its name.
	noprefix := "diff --git x/y.txt x/y.txt\n--- x/y.txt\n+++ x/y.txt\n@@ -1 +1 @@\n-a\n+b\n"
	files, err = r.ParsePatch(t.Context(), noprefix)
	if err != nil || len(files) != 1 || files[0].Path != "x/y.txt" {
		t.Errorf("noprefix: got %+v, %v, want x/y.txt", files, err)
	}

	// A rename between two one-letter directories with diff.noprefix takes
	// its paths from rename from and rename to.
	moved := "diff --git x/foo y/bar\nsimilarity index 50%\nrename from x/foo\nrename to y/bar\n--- x/foo\n+++ y/bar\n@@ -1 +1 @@\n-a\n+b\n"
	files, err = r.ParsePatch(t.Context(), moved)
	if err != nil || len(files) != 1 || files[0].Path != "y/bar" || files[0].From != "x/foo" {
		t.Errorf("moved: got %+v, %v, want y/bar from x/foo", files, err)
	}
}
