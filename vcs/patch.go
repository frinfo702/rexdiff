package vcs

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

// ansi matches the colour codes that git adds when it writes to a pager.
var ansi = regexp.MustCompile(`\x1b\[[0-9;:]*[A-Za-z]`)

// hunkHeader matches "@@ -<old start>[,<old len>] +<new start>[,<new len>] @@".
var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@`)

// patchFile is a file of a patch while ParsePatch reads it.
type patchFile struct {
	File
	git              bool   // the file starts with "diff --git"
	prefixed         bool   // its paths have "a/" and "b/", or other prefixes
	combined         bool   // a merge's diff --cc, which has no two sides
	oldPath, newPath string // from "---" and "+++"; "" for /dev/null
	oldID            string // the old blob, from the index line
	hunks            []hunk
	oldNoEOL         bool // the old side ends with no newline
	newNoEOL         bool
	left             [2]int // the old and new lines that the last hunk still has
}

// hunk is one "@@" part of a file. Each line keeps its prefix: ' ', '-' or '+'.
type hunk struct {
	start, n int // the first old line, counted from 1, and the old lines
	lines    []string
}

// ParsePatch returns the files of a unified diff, as git diff, git show and
// git log -p print it, also with colours. Text that is not a diff, such as
// commit messages, and the combined diffs of merges are skipped. A path that
// is in text more than once keeps its first copy. A file's Old is its blob in
// r if the index line of the patch names one that the hunks fit. Else Old has
// the lines of the hunks only, with blank lines before them, so that the line
// numbers stay right. New is Old with the hunks applied.
func (r *Repo) ParsePatch(ctx context.Context, text string) ([]File, error) {
	// This also strips escape bytes that are in the file itself; such a file
	// fails to match its blob and falls back to blank lines. A pager cannot
	// ask git for --no-color, so it is left so.
	pfs := parsePatch(ansi.ReplaceAllString(text, ""))
	ids := make([]string, len(pfs))
	blobs := make([]blob, len(pfs))
	for i, pf := range pfs {
		if !pf.Binary && pf.Status != StatusAdded && strings.Trim(pf.oldID, "0") != "" {
			ids[i] = pf.oldID
		}
	}
	if err := r.readBlobs(ctx, ids, blobs); err != nil {
		return nil, err
	}
	files := make([]File, len(pfs))
	for i, pf := range pfs {
		if errors.Is(blobs[i].err, ErrTooBig) {
			pf.TooBig = true
		}
		if !pf.Binary && !pf.TooBig {
			pf.Old, pf.New = pf.content(blobs[i].data)
		}
		files[i] = pf.File
	}
	return files, nil
}

// parsePatch splits text, with no colours, into its files.
func parsePatch(text string) []*patchFile {
	var files []*patchFile
	var cur *patchFile
	start := func(git bool) {
		cur = &patchFile{git: git}
		cur.Status = StatusModified
		files = append(files, cur)
	}
	for line := range strings.SplitSeq(text, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if cur != nil && cur.left != [2]int{} {
			if line == "" { // an editor took the space of an empty context line
				line = " "
			}
			body := true
			switch line[0] {
			case ' ':
				cur.left[0]--
				cur.left[1]--
			case '-':
				cur.left[0]--
			case '+':
				cur.left[1]--
			default:
				body = false
			}
			if body {
				h := &cur.hunks[len(cur.hunks)-1]
				h.lines = append(h.lines, line)
				continue
			}
			if line[0] != '\\' {
				cur.left = [2]int{} // a short hunk: read the line as a header
			}
		}
		switch {
		case strings.HasPrefix(line, `\`): // "\ No newline at end of file"
			if cur == nil || len(cur.hunks) == 0 {
				continue
			}
			h := cur.hunks[len(cur.hunks)-1]
			if len(h.lines) == 0 {
				continue
			}
			switch h.lines[len(h.lines)-1][0] {
			case '-':
				cur.oldNoEOL = true
			case '+':
				cur.newNoEOL = true
			default:
				cur.oldNoEOL, cur.newNoEOL = true, true
			}
		case strings.HasPrefix(line, "diff --git "):
			start(true)
			o, n := splitGitPaths(strings.TrimPrefix(line, "diff --git "))
			// With diff.noprefix, a top-level directory of one letter looks
			// like a prefix, but the two paths share it: "x/f x/f".
			cur.prefixed = hasPrefix(o) && hasPrefix(n) && o[0] != n[0]
			if cur.prefixed {
				o, n = o[2:], n[2:]
			}
			cur.oldPath, cur.newPath = o, n
		case strings.HasPrefix(line, "diff --cc "), strings.HasPrefix(line, "diff --combined "):
			start(false)
			cur.combined = true
		case strings.HasPrefix(line, "diff "):
			start(false)
		case strings.HasPrefix(line, "--- "):
			if cur == nil || len(cur.hunks) > 0 {
				start(false)
			}
			// rename from and rename to have set the paths already, without
			// the guess at a prefix that patchPath makes.
			if cur.Status != StatusRenamed {
				cur.oldPath = cur.patchPath(line[4:])
			}
		case strings.HasPrefix(line, "+++ ") && cur != nil:
			if cur.Status != StatusRenamed {
				cur.newPath = cur.patchPath(line[4:])
			}
		case strings.HasPrefix(line, "@@ ") && cur != nil:
			m := hunkHeader.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			h := hunk{start: atoi(m[1]), n: 1}
			if m[2] != "" {
				h.n = atoi(m[2])
			}
			newN := 1
			if m[4] != "" {
				newN = atoi(m[4])
			}
			cur.hunks = append(cur.hunks, h)
			cur.left = [2]int{h.n, newN}
		case cur == nil || len(cur.hunks) > 0:
			// Text between files, such as a commit message.
		case strings.HasPrefix(line, "new file mode"):
			cur.Status = StatusAdded
		case strings.HasPrefix(line, "deleted file mode"):
			cur.Status = StatusDeleted
		case strings.HasPrefix(line, "rename from "), strings.HasPrefix(line, "copy from "):
			cur.oldPath = unquote(line[strings.Index(line, "from ")+5:])
			cur.Status = StatusRenamed
		case strings.HasPrefix(line, "rename to "), strings.HasPrefix(line, "copy to "):
			cur.newPath = unquote(line[strings.Index(line, "to ")+3:])
		case strings.HasPrefix(line, "index "):
			id, _, _ := strings.Cut(strings.TrimPrefix(line, "index "), "..")
			cur.oldID = id
		case strings.HasPrefix(line, "Binary files "), line == "GIT binary patch":
			cur.Binary = true
		}
	}
	// Keep the first copy of a path that is in the patch more than once, as
	// in git log -p, which prints the newest commit first: the comments find
	// a file by its path.
	seen := map[string]bool{}
	var out []*patchFile
	for _, f := range files {
		if f.finish() && !seen[f.Path] {
			seen[f.Path] = true
			out = append(out, f)
		}
	}
	return out
}

// finish sets the path and the status of f from what parsePatch read. It
// returns false if f has no path, or if it is a combined diff, which rexdiff
// cannot show with two sides.
func (f *patchFile) finish() bool {
	switch {
	case f.Status == StatusAdded || f.oldPath == "":
		f.Status, f.Path, f.oldNoEOL = StatusAdded, f.newPath, false
	case f.Status == StatusDeleted || f.newPath == "":
		f.Status, f.Path = StatusDeleted, f.oldPath
	default:
		f.Path = f.newPath
		if f.Status == StatusRenamed {
			f.From = f.oldPath
		}
	}
	return f.Path != "" && !f.combined
}

// content returns the old and the new text of f. old is the old blob, or ""
// if there is none.
func (f *patchFile) content(old string) (string, string) {
	oldLines := lines(old)
	newLines, tail, ok := f.apply(oldLines)
	oldNoEOL := old != "" && !strings.HasSuffix(old, "\n")
	if !ok { // the blob is not the old side of the hunks, or there is none
		oldLines, oldNoEOL = f.padded(), f.oldNoEOL
		if newLines, tail, ok = f.apply(oldLines); !ok {
			newLines = oldLines
		}
	}
	newNoEOL := f.newNoEOL
	if tail {
		newNoEOL = oldNoEOL
	}
	return join(oldLines, oldNoEOL), join(newLines, newNoEOL)
}

// apply returns old with the hunks of f applied. tail tells if the last
// lines come from old, after the last hunk. It fails if a line of a hunk
// is not in old.
func (f *patchFile) apply(old []string) (out []string, tail, ok bool) {
	pos := 0
	for _, h := range f.hunks {
		at := h.at()
		if at < pos || at > len(old) {
			return nil, false, false
		}
		out = append(out, old[pos:at]...)
		pos = at
		for _, l := range h.lines {
			switch l[0] {
			case ' ', '-':
				if pos >= len(old) || old[pos] != l[1:] {
					return nil, false, false
				}
				if l[0] == ' ' {
					out = append(out, l[1:])
				}
				pos++
			case '+':
				out = append(out, l[1:])
			}
		}
	}
	return append(out, old[pos:]...), pos < len(old), true
}

// padded returns the old lines that the hunks of f show, at their line
// numbers. Blank lines fill the gaps.
func (f *patchFile) padded() []string {
	var old []string
	for _, h := range f.hunks {
		for len(old) < h.at() {
			old = append(old, "")
		}
		for _, l := range h.lines {
			if l[0] != '+' {
				old = append(old, l[1:])
			}
		}
	}
	return old
}

// at returns the index in the old lines where h starts. A hunk with no old
// lines comes after its start line.
func (h hunk) at() int {
	if h.n == 0 {
		return h.start
	}
	return h.start - 1
}

// lines splits s into lines with no newlines.
func lines(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
}

// join puts ls back together, with a newline after the last line unless
// noEOL.
func join(ls []string, noEOL bool) string {
	if len(ls) == 0 {
		return ""
	}
	s := strings.Join(ls, "\n")
	if !noEOL {
		s += "\n"
	}
	return s
}

// splitGitPaths returns the two paths of "a/<path> b/<path>". The paths
// can have spaces, so for unquoted paths it takes the two halves.
func splitGitPaths(s string) (string, string) {
	if strings.HasPrefix(s, `"`) {
		if q, err := strconv.QuotedPrefix(s); err == nil {
			return unquote(q), unquote(strings.TrimSpace(s[len(q):]))
		}
	}
	if i := strings.Index(s, ` "`); i >= 0 {
		return s[:i], unquote(s[i+1:])
	}
	n := (len(s) - 1) / 2
	return s[:n], s[n+1:]
}

// patchPath returns the path of a "---" or "+++" line of f, or "" for
// /dev/null. diff -u puts a tab and a date after the path, and git a tab
// after a path with spaces.
func (f *patchFile) patchPath(s string) string {
	s, _, _ = strings.Cut(s, "\t")
	s = unquote(s)
	switch {
	case s == "/dev/null":
		return ""
	case f.prefixed && hasPrefix(s):
		return s[2:]
	}
	return s
}

// hasPrefix reports whether p starts with a one-letter prefix of git, as
// "a/" or "b/", or "i/" or "w/" of diff.mnemonicPrefix.
func hasPrefix(p string) bool { return len(p) > 2 && p[1] == '/' }

// unquote returns the path in s, which git quotes if it has special
// characters.
func unquote(s string) string {
	if u, err := strconv.Unquote(s); err == nil {
		return u
	}
	return s
}

func atoi(s string) int {
	n, _ := strconv.Atoi(s)
	return n
}
