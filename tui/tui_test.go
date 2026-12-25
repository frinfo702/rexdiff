package tui

import (
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/frinfo702/rexdiff/diff"
	"github.com/frinfo702/rexdiff/rex"
	"github.com/frinfo702/rexdiff/vcs"
)

// newTestModel makes a repository and a model that shows it. The branch
// main has a.go. The branch feat adds b.go. The working tree changes a.go.
func newTestModel(t testing.TB) (model, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) { git(t, dir, args...) }
	run("init", "-q", "-b", "main")
	write(t, dir, "a.go", "package a\n\nfunc A() int {\n\treturn 1\n}\n")
	run("add", ".")
	run("commit", "-qm", "init")
	run("checkout", "-qb", "feat")
	write(t, dir, "b.go", "package a\n")
	run("add", ".")
	run("commit", "-qm", "add b")
	write(t, dir, "a.go", "package a\n\nfunc A() int {\n\tx := 2\n\treturn x\n}\n")

	repo, err := vcs.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	m := newModel(t.Context(), Options{Repo: repo}, defaultConfig())
	m.reload()
	m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	return m, dir
}

// git runs git in dir and fails the test if git fails.
func git(t testing.TB, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(
		os.Environ(),
		"GIT_AUTHOR_NAME=t",
		"GIT_AUTHOR_EMAIL=t@t",
		"GIT_COMMITTER_NAME=t",
		"GIT_COMMITTER_EMAIL=t@t",
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %s", args, out)
	}
}

// write writes a file in dir and fails the test if it cannot.
func write(t testing.TB, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// step gives msg to m and returns the new model.
func step(t testing.TB, m model, msg tea.Msg) model {
	t.Helper()
	next, _ := m.Update(msg)
	return *next.(*model)
}

// press sends keys to m. A key is a name, such as "enter", or the text
// that the key types, such as "j".
func press(t *testing.T, m model, keys ...string) model {
	t.Helper()
	named := map[string]rune{
		"enter": tea.KeyEnter,
		"esc":   tea.KeyEscape,
		"home":  tea.KeyHome,
		"end":   tea.KeyEnd,
		"tab":   tea.KeyTab,
		"bksp":  tea.KeyBackspace,
	}
	for _, k := range keys {
		code, ok := named[k]
		switch {
		case ok:
			m = step(t, m, tea.KeyPressMsg{Code: code})
		case len(k) > 1 && strings.Trim(k, "abcdefghijklmnopqrstuvwxyz") == "":
			t.Fatalf("press: no key is named %q", k)
		default:
			m = step(t, m, tea.KeyPressMsg{Code: []rune(k)[0], Text: k})
		}
	}
	return m
}

// view returns the screen of m without escape sequences.
func view(m model) string { return ansi.Strip(m.View().Content) }

// shows reports whether the screen of m has each of texts.
func shows(m model, texts ...string) bool {
	v := view(m)
	for _, s := range texts {
		if !strings.Contains(v, s) {
			return false
		}
	}
	return true
}

// status returns the event that the agent app in block is in state.
func status(block, app string, state rex.State) eventMsg {
	return eventMsg{Block: block, Status: rex.Status{App: app, State: state}}
}

// paths returns the paths of the files in the Changes tab.
func paths(m model) []string {
	var ps []string
	for _, f := range m.files {
		ps = append(ps, f.Path)
	}
	return ps
}

func TestScopes(t *testing.T) {
	m, dir := newTestModel(t)
	if got := paths(m); !slices.Equal(got, []string{"a.go"}) {
		t.Fatalf("uncommitted scope shows %v, want [a.go]", got)
	}
	if f := m.files[0]; f.adds != 2 || f.dels != 1 {
		t.Errorf("a.go: +%d -%d, want +2 -1", f.adds, f.dels)
	}

	m = press(t, m, "b")
	if got := paths(m); !slices.Equal(got, []string{"a.go", "b.go"}) {
		t.Errorf("branch scope vs %s shows %v, want [a.go b.go]", m.base, got)
	}

	// The commit picker lists the newest commit first. The enter key picks it.
	m = press(t, m, "G", "enter")
	if got := paths(m); m.scope != scopeCommits || !slices.Equal(got, []string{"b.go"}) {
		t.Errorf("commits scope shows %v, want [b.go]", got)
	}
	// A click on the commit in the header opens the commit picker again.
	top, _, _ := strings.Cut(view(m), "\n")
	i := strings.Index(top, shortSHA(m.to))
	m = step(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: ansi.StringWidth(top[:i])})
	if m.mode != modeOverlay || m.overlay.kind != overlayCommits {
		t.Errorf("a click on the commit in the header did not open the commit picker")
	}
	m = press(t, m, "esc")

	// The turn scope shows only what changed during the turn of an agent.
	m = press(t, m, "t")
	if !strings.Contains(m.changes.note, "no agent turn") {
		t.Errorf("turn scope before a turn: note %q, want a note that no turn ran", m.changes.note)
	}
	m = step(t, m, status("block:agent", "pi", rex.StateWorking))
	write(t, dir, "c.go", "package a\n")
	m = step(t, m, status("block:agent", "pi", rex.StateIdle))
	if got := paths(m); !slices.Equal(got, []string{"c.go"}) || m.turn.running {
		t.Errorf("turn scope shows %v (running %v), want [c.go]", got, m.turn.running)
	}
	if v := view(m); !strings.Contains(v, "pi · ") {
		t.Errorf("header does not name the agent of the turn:\n%s", v)
	}
}

func TestComment(t *testing.T) {
	m, _ := newTestModel(t)

	// The unified layout uses three rows for the change.
	m = press(t, m, "|")
	if m.splitShown() {
		t.Fatal("| did not turn off the split layout")
	}
	m = press(t, m, "]", "v", "j", "j", "c")
	if m.mode != modeComment {
		t.Fatal("c did not open the comment box")
	}
	m = press(t, m, "h", "i", "enter")
	// The split layout uses two rows for the same change.
	m = step(t, m, tea.WindowSizeMsg{Width: 200, Height: 40})
	m = press(t, m, "|")
	if !m.splitShown() {
		t.Fatal("| did not turn on the split layout")
	}
	m = press(t, m, "home", "]", "v", "j", "c", "o", "k", "enter")

	cs := m.comments.All()
	if len(cs) != 2 {
		t.Fatalf("got %d comments, want 2", len(cs))
	}
	rows := "a.go:4-5\n-\treturn 1\n+\tx := 2\n+\treturn x\n"
	if got, want := m.comments.Review(""), rows+"hi\n\n"+rows+"ok"; got != want {
		t.Errorf("Review:\n%s\nwant:\n%s", got, want)
	}
	if !shows(m, "💬 hi", "2 unsent comments") {
		t.Errorf("view:\n%s\nwant the comments", view(m))
	}

	m = press(t, m, "s")
	if !strings.Contains(m.status, "not inside Rex") {
		t.Errorf("send outside Rex: status %q, want \"not inside Rex\"", m.status)
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	if m = *next.(*model); cmd == nil || m.status != "copied 2 comments" {
		t.Errorf("copy: status %q, command %v", m.status, cmd)
	}

	// Quit asks first, because the comments are not sent.
	if m = press(t, m, "q"); m.overlay == nil || m.overlay.kind != overlayQuit {
		t.Error("q with unsent comments did not ask to confirm")
	}
}

// TestSplitThreshold checks that the diff shows side by side only when the
// main pane is wide enough, in the Diff and in the Guide tab.
func TestSplitThreshold(t *testing.T) {
	m, _ := newTestModel(t)
	if !m.splitShown() {
		t.Fatal("a 120-column screen does not show the diff side by side")
	}
	m = step(t, m, tea.WindowSizeMsg{Width: 40, Height: 40})
	if m.splitShown() {
		t.Error("a 40-column screen shows the diff side by side")
	}
	// The guide column is wider than the file list.
	m.tab, m.guide.sections = tabGuide, []guideSection{{Title: "x", Files: []string{"a.go"}}}
	for w, want := range map[int]bool{120: false, 200: true} {
		m = step(t, m, tea.WindowSizeMsg{Width: w, Height: 40})
		if m.splitShown() != want {
			t.Errorf("guide at %d columns: side by side %v, want %v", w, !want, want)
		}
	}
}

func TestTabs(t *testing.T) {
	m, _ := newTestModel(t)

	m = press(t, m, "4")
	if !shows(m, "Files (2)", "package a") {
		t.Errorf("Files tab:\n%s\nwant 2 files, with a.go shown", view(m))
	}

	// The repository has no remote, so the PR tab shows why.
	m = press(t, m, "5")
	m = step(t, m, m.loadPR()())
	if v := view(m); !strings.Contains(v, "no git remote") {
		t.Errorf("the PR tab does not say that there is no git remote:\n%s", v)
	}
}

// TestPRChecks checks that the PR tab shows the counts of the checks of a
// pull request, and the names of the checks that failed.
func TestPRChecks(t *testing.T) {
	m, _ := newTestModel(t)
	m = press(t, m, "5")
	pr := &vcs.PullRequest{
		Title: "T",
		State: vcs.StateOpen,
		Checks: []vcs.Check{
			{Name: "test", Result: vcs.ResultPass},
			{Name: "docs", Result: vcs.ResultSkip},
			{Name: "build", Result: vcs.ResultFail},
			{Name: "e2e", Result: vcs.ResultPending},
		},
	}
	m = step(t, m, prMsg{pr: pr})
	if !shows(m, "checks: ✓ 2  ✗ 1  ◌ 1", "✗ build") {
		t.Errorf("the PR tab does not show the checks:\n%s", view(m))
	}
}

// TestSmallScreens presses every key on screens down to 1x1. The program
// must not panic, and the view must fit the screen.
func TestSmallScreens(t *testing.T) {
	keys := []string{
		"w", "j", "v", "j", "c", "\x1b[31mx\x07", "enter", "f", "F", "]", "[", "n", "N",
		"|", "p", "m", "t", "b", "u", "G", "esc", "/", "a", "esc", ":", "2", "enter", "?",
		"esc", "2", "j", "m", "3", "1", "x", "d", "y", "s", "esc", "q", "esc", "home",
	}
	sizes := []struct{ w, h int }{
		{0, 0}, {1, 1}, {2, 2}, {10, 3}, {20, 5}, {40, 4}, {200, 6},
	}
	for _, size := range sizes {
		m, _ := newTestModel(t)
		m = step(t, m, tea.WindowSizeMsg{Width: size.w, Height: size.h})
		for _, k := range keys {
			m = press(t, m, k)
			lines := strings.Split(view(m), "\n")
			if len(lines) > max(size.h, 1) {
				t.Errorf("%dx%d after %q: %d lines", size.w, size.h, k, len(lines))
			}
			for _, l := range lines {
				if w := ansi.StringWidth(l); w > max(size.w, 1) {
					t.Errorf("%dx%d after %q: line width %d: %q", size.w, size.h, k, w, l)
					break
				}
			}
		}
	}
}

// TestDragAfterReload drags while the pane gets shorter. The program must
// not panic.
func TestDragAfterReload(t *testing.T) {
	m, _ := newTestModel(t)
	m.drag = dragState{active: true, gutter: true, moved: true, start: 48}
	m = step(t, m, tea.MouseReleaseMsg{Button: tea.MouseLeft})

	m.changes.set(nil, nil) // a reload found no changes
	m.drag = dragState{active: true}
	m = step(t, m, tea.MouseMotionMsg{Button: tea.MouseLeft, Y: m.h})
	view(m)
}

// screenY returns the screen line of row i of the current pane.
func screenY(t *testing.T, m model, i int) int {
	t.Helper()
	_, rowAt := m.mainLines(m.bodyHeight())
	y := slices.Index(rowAt, i)
	if y < 0 {
		t.Fatalf("row %d is not on the screen", i)
	}
	return bodyY + y
}

// click presses and releases the left button at x, y.
func click(t *testing.T, m model, x, y int) model {
	t.Helper()
	m = step(t, m, tea.MouseClickMsg{Button: tea.MouseLeft, X: x, Y: y})
	return step(t, m, tea.MouseReleaseMsg{Button: tea.MouseLeft, X: x, Y: y})
}

// TestClickOldNumber clicks the old line number of an unchanged line. The
// comment goes on the new side, so that it shows and d can delete it.
func TestClickOldNumber(t *testing.T) {
	m, _ := newTestModel(t)
	equal := func(r diff.Row) bool { return r.Kind == diff.KindEqual }
	i := slices.IndexFunc(m.changes.rows, equal)
	m = click(t, m, m.mainX()+gutter, screenY(t, m, i))
	m = press(t, m, "h", "i", "enter")
	if v := view(m); !strings.Contains(v, "💬 hi") {
		t.Errorf("the comment does not show:\n%s", v)
	}
	if m = press(t, m, "d"); m.comments.Len() != 0 {
		t.Errorf("d did not delete the comment: %+v", m.comments.All())
	}
}

// TestClickCommentBox clicks while the comment box is open. No click
// changes the draft or closes the box.
func TestClickCommentBox(t *testing.T) {
	m, _ := newTestModel(t)
	m = press(t, m, "]", "c", "h", "i")
	_, rowAt := m.mainLines(m.bodyHeight())
	box := bodyY + slices.Index(rowAt, m.changes.cur) + 1
	clicks := []struct {
		where string
		y     int
	}{
		{"on", box},
		{"outside", screenY(t, m, 0)},
	}
	for _, c := range clicks {
		m = click(t, m, m.mainX()+6, c.y)
		if m.mode != modeComment || m.editor.Value() != "hi" {
			t.Errorf("a click %s the box: mode %v, draft %q; want the box open with hi",
				c.where, m.mode, m.editor.Value())
		}
	}
}

// TestSendError sends the review when Rex fails. The footer shows the
// error of Rex.
func TestSendError(t *testing.T) {
	m, dir := newTestModel(t)
	bin := filepath.Join(dir, "rex")
	script := "#!/bin/sh\necho 'Error: no Rex server' >&2\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("REX_SESSION", "S")
	t.Setenv("REX_BIN_DIR", dir)
	m.rex = rex.FromEnv()
	m = press(t, m, "]", "c", "h", "i", "enter")
	m = step(t, m, m.deliver(rex.Agent{Block: "b", Name: "pi"})())
	if !strings.Contains(m.status, "no Rex server") {
		t.Errorf("status %q, want the error of Rex", m.status)
	}
}

// TestMissingHead removes the object of the HEAD commit. The Changes tab
// shows the error, and not each file as added.
func TestMissingHead(t *testing.T) {
	m, dir := newTestModel(t)
	sha, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	hex := strings.TrimSpace(string(sha))
	obj := filepath.Join(dir, ".git", "objects", hex[:2], hex[2:])
	if err := os.Remove(obj); err != nil {
		t.Fatal(err)
	}
	m.reload()
	if v := view(m); len(m.files) > 0 || !strings.Contains(v, "unknown revision HEAD") {
		t.Errorf("files %v, want none and the error:\n%s", paths(m), v)
	}
}

// errorHas reports whether err is not nil and has each of texts.
func errorHas(err error, texts ...string) bool {
	if err == nil {
		return false
	}
	for _, s := range texts {
		if !strings.Contains(err.Error(), s) {
			return false
		}
	}
	return true
}

// TestParseConfig checks the settings that the Rex action sends as JSON.
// Each action of herdr-reviewr has a key. An unknown key or a bad value is
// an error.
func TestParseConfig(t *testing.T) {
	// The actions in herdr-reviewr's src/keymap.rs.
	names := strings.Fields(`base-pick collapse comment comments commit-pick copy
		delete down edit expand find goto-line half-down half-up keys navigator-grow
		navigator-hide navigator-position navigator-shrink next-comment next-file
		next-hunk open-pr page-down page-up prev-comment prev-file prev-hunk quit
		quit-discard refresh rendered scope-branch scope-commits scope-last-turn
		scope-uncommitted search select send split tab-all-files tab-changes tab-pr up
		wrap`)
	keys := map[string][]string{}
	for _, n := range names {
		keys[n] = []string{"x"}
	}
	all, err := json.Marshal(map[string]any{"keybindings": keys})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := parseConfig(string(all)); err != nil {
		t.Errorf("every action: %v", err)
	}

	unknown := []struct{ text, key string }{
		{`{"layuot": "split"}`, `"layuot"`},
		{`{"keybindings": {"next-fiel": ["x"]}}`, `"keybindings.next-fiel"`},
		{`{"colour": "red"}`, `"colour"`},
		// Lua keys are case-sensitive, so a key in another case is unknown,
		// and cannot skip the checks.
		{`{"EDITOR": " "}`, `"EDITOR"`},
		{`{"keybindings": {"Send": ["x"]}}`, `"keybindings.Send"`},
	}
	for _, c := range unknown {
		if _, err := parseConfig(c.text); !errorHas(err, "config: unknown key "+c.key) {
			t.Errorf("config %s: error %v, want unknown key %s", c.text, err, c.key)
		}
	}

	// Each bad value is an error that names the key, the allowed values,
	// and the value.
	const (
		editor  = "editor: expected a command with only {file} and {line}"
		opener  = "url_opener: expected a command with only {url}"
		scopes  = "default_scope: expected one of uncommitted, branch, last-turn"
		mdView  = "markdown_view: expected one of source, rendered"
		host    = "gitlab_host: expected a bare hostname"
		keyList = "keybindings.send: expected a list of keys"
	)
	bad := []struct{ text, want string }{
		{`{"layout": "sideways"}`, `layout: expected one of unified, split, not "sideways"`},
		{`{"default_scope": "commits"}`, scopes + `, not "commits"`},
		{`{"markdown_view": "preview"}`, mdView + `, not "preview"`},
		{`{"file_list": "top"}`, `file_list: expected one of right, left, not "top"`},
		{`{"file_list_width": 3}`, `file_list_width: expected 16 or more, not "3"`},
		{`{"editor": " "}`, editor + `, not " "`},
		{`{"editor": "code {fil"}`, editor + `, not "code {fil"`},
		{`{"editor": "code {FILE}"}`, `editor: expected`},
		{`{"url_opener": "open {ur}"}`, opener + `, not "open {ur}"`},
		{`{"review_prefix": ""}`, `review_prefix: expected text, not ""`},
		{`{"gitlab_host": "https://git.x"}`, host + `, not "https://git.x"`},
		{`{"keybindings": {"send": []}}`, keyList},
		// Lua encodes an empty table as an object.
		{`{"keybindings": {"send": {}}}`, keyList + `, not a table`},
		{`{"keybindings": {"send": [1]}}`, `keybindings.send.0: expected text, not a number`},
		{`{"layout": 1}`, `layout: expected text, not a number`},
		{`{"file_list_width": 40.5}`, `file_list_width: expected a whole number, not a number`},
		{`{"file_list_width": "wide"}`, `file_list_width: expected a whole number, not text`},
		{`{"focus_agent_after_send": "yes"}`, `expected true or false, not text`},
		{`["layout"]`, `config: expected a table of settings`},
		{`{"layout": `, `config: `},
		{`{"layout": "split", "layout": "unified"}`, `duplicate`},
	}
	for _, c := range bad {
		if _, err := parseConfig(c.text); !errorHas(err, c.want) {
			t.Errorf("config %s: error %v, want %s", c.text, err, c.want)
		}
	}

	good := `{
		"editor": "code -g {file}:{line}",
		"gitlab_host": "git.corp.example",
		"focus_agent_after_send": false,
		"file_list": "left",
		"diff_signs": true
	}`
	c, err := parseConfig(good)
	if err != nil {
		t.Fatalf("good config: %v", err)
	}
	if c.focusAgent() || c.FileList != positionLeft || c.Layout != LayoutSplit || !c.DiffSigns {
		t.Errorf("good config = %+v, want no focus, the list on the left, "+
			"the default layout, and signs", c)
	}
	if c, err := parseConfig(""); err != nil || c.Layout != defaultConfig().Layout {
		t.Errorf(`parseConfig("") = %+v, %v; want the defaults`, c, err)
	}
}

// TestDiffSigns checks that a bar marks a changed line by default, and
// that the setting diff_signs changes the bar to + and -.
func TestDiffSigns(t *testing.T) {
	line := func(m model, code string) string {
		for l := range strings.Lines(view(m)) {
			if strings.Contains(l, code) {
				return l
			}
		}
		return ""
	}
	m, _ := newTestModel(t)
	if l := line(m, "x := 2"); !strings.Contains(l, "▌     x := 2") {
		t.Errorf("by default, the inserted line is %q, want a bar", l)
	}
	cfg, err := parseConfig(`{"diff_signs": true}`)
	if err != nil {
		t.Fatal(err)
	}
	m.cfg = cfg
	m.rerender()
	if l := line(m, "x := 2"); !strings.Contains(l, "+     x := 2") {
		t.Errorf("with diff_signs, the inserted line is %q, want +", l)
	}
	if l := line(m, "return 1"); !strings.Contains(l, "-     return 1") {
		t.Errorf("with diff_signs, the deleted line is %q, want -", l)
	}
}

// TestConfigFlags checks that the flags win over the settings, and that
// the settings set the keys and the file list.
func TestConfigFlags(t *testing.T) {
	m, _ := newTestModel(t)
	cfg, err := parseConfig(`{
		"layout": "unified",
		"default_scope": "branch",
		"file_list": "left",
		"file_list_width": 40,
		"keybindings": {"split": ["X"]}
	}`)
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Repo: m.repo, Layout: LayoutSplit}
	m = newModel(t.Context(), o, cfg)
	if !m.split || m.scope != ScopeBranch || !m.listLeft || m.listW != 40 {
		t.Errorf("split %v, scope %q, list left %v, width %d; want true, branch, true, 40",
			m.split, m.scope, m.listLeft, m.listW)
	}
	o.Scope = ScopeLastTurn
	if m := newModel(t.Context(), o, cfg); m.scope != ScopeLastTurn {
		t.Errorf("scope %q; want the flag, last-turn", m.scope)
	}
	m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	m = press(t, m, "X")
	if m.split {
		t.Error("the key X of the configuration did not change the layout")
	}
}

// TestNotice checks that the footer shows all of a long notice, on its own
// lines, so that the user can read what went wrong.
func TestNotice(t *testing.T) {
	m, _ := newTestModel(t)
	// The path makes the first line end in "--" at column 82, past the
	// edge, if the wrap breaks at the hyphen.
	notice := `cannot upgrade rexdiff.lua: /Users/rednafi/.config/rex/rexdiff.lua has no line ` +
		`"-- rexdiff code below. Install and upgrades replace it. Do not edit this line.", ` +
		strings.Repeat("the end word ", 20) + "LAST " + strings.Repeat("x", 100)
	m = newModel(t.Context(), Options{Repo: m.repo, Notice: notice}, defaultConfig())
	m = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 30})
	view := ansi.Strip(m.View().Content)
	// Each word of the notice is in the view, so a hyphen does not push
	// "--" past the edge of the screen.
	words := strings.Fields(view)
	for _, w := range strings.Fields(notice)[:30] {
		if !slices.Contains(words, w) {
			t.Errorf("the view does not show %q of the notice:\n%s", w, view)
		}
	}
	if !strings.Contains(view, strings.Repeat("x", 80)) {
		t.Errorf("the view does not show the start of a word wider than the screen")
	}
	for line := range strings.SplitSeq(view, "\n") {
		if ansi.StringWidth(line) > 80 {
			t.Errorf("line wider than the screen: %q", line)
		}
	}
}

// TestPalette checks that inserted lines get their tint from the green of
// the terminal, as in pi's system theme.
func TestPalette(t *testing.T) {
	m, _ := newTestModel(t)
	m = step(t, m, tea.BackgroundColorMsg{Color: color.Black})
	// The tint is black, mixed 16% toward pure green.
	const tint = "48;2;0;40;0m"
	if strings.Contains(m.View().Content, tint) {
		t.Fatal("the view has the tint before the terminal reports its green")
	}
	m = step(t, m, uv.UnknownOscEvent("\x1b]4;2;rgb:0000/ffff/0000\x1b\\"))
	if !strings.Contains(m.View().Content, tint) {
		t.Error("inserted lines are not tinted toward the green of the terminal")
	}
}

// wrapModel shows a change that makes line 4 of a.go too long for the
// screen, which is 80 columns wide. Wrap is off, and the diff is unified so
// that the wrapped rows are easy to count.
func wrapModel(t *testing.T) (m model, dir, long string) {
	t.Helper()
	m, dir = newTestModel(t)
	long = "\treturn " + strings.Repeat("x + ", 40) + "1"
	write(t, dir, "a.go", "package a\n\nfunc A() int {\n"+long+"\n}\n")
	m.reload()
	m.split = false
	m = step(t, m, tea.WindowSizeMsg{Width: 80, Height: 40})
	return m, dir, long
}

// twoHunks commits 20 equal lines below line 4 of a.go. Then it changes
// line 4 and the line below the 20 lines, so the change has two hunks.
func twoHunks(t *testing.T, m model, dir, long string) model {
	t.Helper()
	same := strings.Repeat("\tx++\n", 20)
	write(t, dir, "a.go", "package a\n\nfunc A() int {\n\treturn 1\n"+same+"}\n")
	git(t, dir, "commit", "-qam", "same")
	write(t, dir, "a.go", "package a\n\nfunc A() int {\n"+long+"\n"+same+"\treturn 9\n}\n")
	m.reload()
	return m
}

// TestWrap checks that the w key toggles wrap, and that the cursor moves
// by source lines. A comment on wrapped lines gets the same
// snippet.
func TestWrap(t *testing.T) {
	m, _, long := wrapModel(t)
	cut := len(m.changes.lines)

	m = press(t, m, "w")
	if !m.wrap || len(m.changes.lines) <= cut {
		t.Fatalf("w: wrap %v, %d lines, want more than %d",
			m.wrap, len(m.changes.lines), cut)
	}
	if v := view(m); !strings.Contains(v, "x + 1") {
		t.Errorf("the end of the long line does not show:\n%s", v)
	}
	m = press(t, m, "]")
	for range len(m.changes.lines) {
		if m.changes.cont(m.changes.cur) {
			t.Fatalf("the cursor is on a continued row %d", m.changes.cur)
		}
		m = press(t, m, "j")
	}

	m = press(t, m, "home", "]", "v", "j", "c", "o", "k", "enter")
	cs := m.comments.All()
	want := "\n-\treturn 1\n+" + long + "\nok"
	if r := m.comments.Review(""); len(cs) != 1 || !strings.HasSuffix(r, want) {
		t.Fatalf("Review:\n%s\nwant one comment that ends with:%s", r, want)
	}
	// The comment shows below the last row of the wrapped line.
	lines := strings.Split(view(m), "\n")
	i := slices.IndexFunc(lines, func(l string) bool {
		return strings.Contains(l, "💬 ok")
	})
	if i < 1 || !strings.Contains(lines[i-1], "x + 1") {
		t.Errorf("the comment is not below the end of the line:\n%s", view(m))
	}

	// The sideways scroll applies only without wrap.
	if m = step(t, m, tea.KeyPressMsg{Code: tea.KeyRight}); m.changes.xoff != 0 {
		t.Errorf("→ with wrap scrolled to %d", m.changes.xoff)
	}
	if m = press(t, m, "w"); m.wrap || len(m.changes.lines) != cut {
		t.Errorf("w again: wrap %v, %d lines, want %d", m.wrap, len(m.changes.lines), cut)
	}
	// A w in the Files tab applies to the Changes tab too.
	if m = press(t, m, "2", "w", "w", "1"); len(m.changes.lines) != cut {
		t.Errorf("w in the Files tab: the Changes tab has %d lines, want %d",
			len(m.changes.lines), cut)
	}
}

// TestWrapKeepsCursor checks that w keeps the cursor on its source line or
// on its hunk header.
func TestWrapKeepsCursor(t *testing.T) {
	m, dir, long := wrapModel(t)
	m = press(t, m, "end", "w")
	if got := m.target(m.changes.cur, diff.SideNew).line; got != 5 {
		t.Errorf("w moved the cursor from line 5 to line %d", got)
	}

	m = twoHunks(t, m, dir, long)
	m.changes.cur = hunks(m)[1]
	if m = press(t, m, "w"); m.changes.cur != hunks(m)[1] {
		t.Errorf("w moved the cursor from the second hunk header to row %+v",
			m.changes.rows[m.changes.cur])
	}
}

// hunks returns the rows of the hunk headers in the Changes tab.
func hunks(m model) []int {
	var rs []int
	for i, r := range m.changes.rows {
		if r.Kind == diff.KindHunk {
			rs = append(rs, i)
		}
	}
	return rs
}

// TestTallLine checks a wrapped line that is taller than the screen.
func TestTallLine(t *testing.T) {
	m, dir, long := wrapModel(t)
	m = press(t, m, "w")
	m = twoHunks(t, m, dir, long)
	m = step(t, m, tea.WindowSizeMsg{Width: 30, Height: 12})

	// The wheel scrolls past the line.
	m = press(t, m, "home")
	wheel := []tea.MouseButton{tea.MouseWheelDown, tea.MouseWheelDown, tea.MouseWheelUp}
	for _, b := range wheel {
		top := m.changes.top
		m = step(t, m, tea.MouseWheelMsg{Button: b, X: 1, Y: 5})
		m = step(t, m, tea.BlurMsg{}) // a later event keeps the view
		if m.changes.top == top {
			t.Fatalf("the wheel stopped at row %d of %d", top, len(m.changes.lines))
		}
	}
	// A taller screen shows more rows, not blank space below the view.
	m = step(t, m, tea.WindowSizeMsg{Width: 30, Height: 40})
	if last := max(len(m.changes.lines)-m.bodyHeight(), 0); m.changes.top > last {
		t.Errorf("top %d of %d rows on a screen of %d rows",
			m.changes.top, len(m.changes.lines), m.bodyHeight())
	}
	if m = press(t, m, "j"); m.changes.top > m.changes.cur {
		t.Errorf("j does not show the cursor: top %d, cursor %d",
			m.changes.top, m.changes.cur)
	}

	// A cursor on the line shows its first rows. The
	// comment box shows below the last row. A c on a line with a comment
	// edits the comment.
	m = step(t, m, tea.WindowSizeMsg{Width: 30, Height: 12})
	m = press(t, m, "home")
	for m.changes.rows[m.changes.cur].New != 4 {
		m = press(t, m, "j")
	}
	if v := view(m); !strings.Contains(v, "return x") {
		t.Errorf("the first rows of the line do not show:\n%s", v)
	}
	m = press(t, m, "c", "o", "k", "enter", "c", "z", "z")
	lines := strings.Split(view(m), "\n")
	has := func(s string) func(string) bool {
		return func(l string) bool { return strings.Contains(l, s) }
	}
	i := slices.IndexFunc(lines, has("okzz"))
	if i < 0 || !slices.ContainsFunc(lines[:i], has("+ 1")) {
		t.Errorf("the comment box is not below the end of the line:\n%s", view(m))
	}
	if strings.Contains(view(m), "💬 ok") {
		t.Errorf("the comment shows above the box that edits it:\n%s", view(m))
	}
}

// TestHostileText puts escape sequences in outside data: a file name, a
// comment, an agent, and an error from Rex. The screen must not get them
// raw. The diff tests check the review text.
func TestHostileText(t *testing.T) {
	const osc = "\x1b]0;owned\x07" // sets the title of the terminal
	raw := func(where string, m model) {
		t.Helper()
		if strings.Contains(m.View().Content, osc) {
			t.Errorf("%s: the screen has the escape sequence raw", where)
		}
	}
	m, dir := newTestModel(t)
	write(t, dir, "e"+osc+"\n.go", "x"+osc+"\n")
	m.reload()
	raw("file list", m)
	m = press(t, m, "f", "]", "c")
	m = step(t, m, tea.PasteMsg{Content: "hi" + osc + "\x1b[201~\r"})
	m = press(t, m, "enter")
	raw("comment", m)
	if cs := m.comments.All(); len(cs) != 1 || !strings.HasPrefix(cs[0].Path, "e\x1b") {
		t.Fatalf("comments %+v, want one on the file with the escape sequence", cs)
	}

	m = step(t, m, sentMsg{agent: rex.Agent{Name: "pi" + osc}})
	raw("the status after a send", m)
	m = step(t, m, sentMsg{err: errors.New("Rex" + osc)})
	raw("the status after an error", m)
	m = step(t, m, status("b", "pi"+osc, rex.StateWorking))
	m = press(t, m, "t")
	raw("the turn in the header", m)
}

// TestMouseOffScreen sends mouse events outside the screen, also while an
// overlay is open and the screen changes size. The program must not panic.
func TestMouseOffScreen(t *testing.T) {
	m, _ := newTestModel(t)
	for _, keys := range [][]string{{}, {"G"}, {"/"}, {"2"}, {"3"}} {
		m = press(t, m, keys...)
		points := []struct{ x, y int }{
			{-1, -1}, {-50, 3}, {3, -50}, {1 << 30, 1 << 30}, {m.w, m.h},
		}
		for _, pt := range points {
			mouse := tea.Mouse{X: pt.x, Y: pt.y, Button: tea.MouseLeft}
			m = step(t, m, tea.MouseClickMsg(mouse))
			m = step(t, m, tea.MouseMotionMsg(mouse))
			m = step(t, m, tea.MouseReleaseMsg(mouse))
			mouse.Button = tea.MouseWheelDown
			m = step(t, m, tea.MouseWheelMsg(mouse))
		}
		m = step(t, m, tea.WindowSizeMsg{Width: 5, Height: 3})
		m = press(t, m, "w", "w", "w")
		m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
		view(m)
		m = press(t, m, "esc", "1")
	}
}

// TestEmptyRepo presses keys in each tab of a repository with no commits
// and no files, with key bindings that conflict. The program must not
// panic.
func TestEmptyRepo(t *testing.T) {
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	repo, err := vcs.Open(t.Context(), dir)
	if err != nil {
		t.Fatal(err)
	}
	cfg := defaultConfig()
	cfg.Keybindings = keybindings{
		Down:    []string{},
		Comment: []string{"j", "c"},
		Send:    []string{"x"},
		Copy:    []string{"x"},
	}
	m := newModel(t.Context(), Options{Repo: repo}, cfg)
	m.reload()
	keys := []string{
		"j", "k", "v", "c", "x", "enter", "f", "]", "n", "|", "m", "t", "b", "g", "G",
		"enter", "B", "enter", "/", "a", "enter", ":", "9", "enter", "l", "esc", "e", "d",
		"y", "s", "o", "r", "z", "<", "home", "end", "w", "esc",
	}
	for _, tab := range []string{"1", "2", "3", "4", "5"} {
		m = press(t, m, tab)
		for _, k := range keys {
			m = press(t, m, k)
			view(m)
		}
	}
}

// TestFooterHints checks the footer in the select and the find modes. It
// shows the keys of the mode.
func TestFooterHints(t *testing.T) {
	m, _ := newTestModel(t)
	if m = press(t, m, "]", "v"); !strings.Contains(view(m), "extend") {
		t.Errorf("select mode: the footer has no hint:\n%s", view(m))
	}
	m = press(t, m, "esc")
	m = step(t, m, tea.KeyPressMsg{Code: 'f', Mod: tea.ModCtrl})
	m = press(t, m, "r", "e", "t", "u", "r", "n", "enter")
	if !strings.Contains(view(m), "next/prev match") {
		t.Errorf("find mode: the footer has no hint:\n%s", view(m))
	}
}

// TestOverview checks that the Overview tab tells the branch, its base,
// the commits ahead, and the size of the changes, from git alone.
func TestOverview(t *testing.T) {
	m, _ := newTestModel(t)
	m = press(t, m, "1")
	if !shows(m, "main ← feat", "↑ 1 ahead", "↓ 0 behind", "not pushed", "Commits  1", "add b", "1 file") {
		t.Errorf("Overview tab:\n%s", view(m))
	}
}

// TestGuide runs a fake agent that writes a guide. The guide shows its
// first section beside the diff of its file, and the file that it leaves
// out goes in a last section.
func TestGuide(t *testing.T) {
	t.Setenv("HOME", t.TempDir()) // the cache of the guides
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m, dir := newTestModel(t)
	write(t, dir, "c.go", "package a\n")
	m.reload()
	m.cfg.GuideAgent = `cat >/dev/null; echo 'Sure: {"sections":[{"title":"Use a local in A","summary":"A keeps x.","files":["a.go","gone.go"]}]}'`

	next, cmd := m.Update(tea.KeyPressMsg{Code: '2', Text: "2"})
	m = *next.(*model)
	if cmd == nil || !m.guide.running {
		t.Fatal("the Guide tab did not start the agent")
	}
	for _, c := range cmd().(tea.BatchMsg) { // the agent, not the frame of the shimmer
		if msg, ok := c().(guideMsg); ok {
			m = step(t, m, msg)
		}
	}
	if !shows(m, "Use a local in A", "01 / 02", "A keeps x.", "x := 2") {
		t.Errorf("Guide tab:\n%s", view(m))
	}
	// gone.go has no changes; c.go is in no section.
	m = press(t, m, "f", "f")
	if !shows(m, "Other changes", "02 / 02", "c.go") {
		t.Errorf("Guide tab, last section:\n%s", view(m))
	}

	// The guide of the same trees comes from the disk the next time.
	m2, _ := newTestModel(t)
	m2.shownTrees = m.shownTrees
	if m2.ensureGuide(); len(m2.guide.sections) != 1 {
		t.Errorf("the guide was not kept: %+v", m2.guide)
	}
}

// TestShimmer checks that the band of the shimmer moves along the text
// and keeps the text.
func TestShimmer(t *testing.T) {
	a, b := shimmer(dimStyle, "Guide", 3*guideFrame, true), shimmer(dimStyle, "Guide", 4*guideFrame, true)
	if a == b || ansi.Strip(a) != "Guide" || ansi.Strip(b) != "Guide" {
		t.Errorf("shimmer: %q, %q", a, b)
	}
}

// TestParseGuide checks that parseGuide finds the JSON in the answer and
// drops the sections that are empty.
func TestParseGuide(t *testing.T) {
	out := "```json\n{\"sections\":[{\"title\":\"T\",\"summary\":\"S\",\"files\":[\"a\",\"a\",\"\"]},{\"title\":\"\",\"files\":[\"b\"]}]}\n```"
	secs, err := parseGuide(out)
	if err != nil || len(secs) != 1 || !slices.Equal(secs[0].Files, []string{"a"}) {
		t.Errorf("parseGuide = %+v, %v", secs, err)
	}
	if _, err := parseGuide("I can't do that"); err == nil {
		t.Error("parseGuide of no JSON: no error")
	}
}

// TestHideList checks that z hides the file list and gives j and k back to
// the code, and that tab on a hidden list shows it again.
func TestHideList(t *testing.T) {
	m, _ := newTestModel(t)
	m = press(t, m, "tab", "z")
	if m.listWidth() != 0 || m.focusList {
		t.Fatalf("z: list width %d, focus %v", m.listWidth(), m.focusList)
	}
	m = press(t, m, "tab")
	if m.listWidth() == 0 || !m.focusList {
		t.Fatalf("tab: list width %d, focus %v", m.listWidth(), m.focusList)
	}
}

// TestMoreContext checks that + shows more unchanged lines around a
// change, that - shows fewer, and that a click on a hunk header shows more.
func TestMoreContext(t *testing.T) {
	m, dir := newTestModel(t)
	var src strings.Builder
	for i := range 40 {
		fmt.Fprintf(&src, "// line %d\n", i+1)
	}
	write(t, dir, "a.go", src.String())
	git(t, dir, "commit", "-qam", "long")
	write(t, dir, "a.go", strings.Replace(src.String(), "line 30\n", "changed\n", 1))
	m.reload()
	shown := func(line int) bool { return m.changes.rowOf(diff.SideNew, line) >= 0 }
	if shown(20) {
		t.Fatal("line 20 shows before + is pressed")
	}
	if m = press(t, m, "+"); !shown(20) {
		t.Error("+ did not show line 20")
	}
	if m = press(t, m, "-"); shown(20) {
		t.Error("- did not hide line 20")
	}
	h := slices.IndexFunc(m.changes.rows[1:], func(r diff.Row) bool { return r.Kind == diff.KindHunk }) + 1
	_, rowAt := m.mainLines(m.bodyHeight())
	m = click(t, m, m.mainX()+gutter+4, bodyY+slices.Index(rowAt, h))
	if !shown(20) {
		t.Error("a click on the hunk header did not show line 20")
	}
}

// TestCursorLine checks that the line at the cursor gets a tint, and that
// the cursor_line setting turns it off.
func TestCursorLine(t *testing.T) {
	m, _ := newTestModel(t)
	m = step(t, m, tea.BackgroundColorMsg{Color: color.Black})
	m = press(t, m, "]")
	sgr := m.cursorLineSGR()
	if sgr == "" || !strings.Contains(m.View().Content, sgr) {
		t.Fatal("the cursor line has no tint")
	}
	m.cfg.CursorLine = false
	if m.cursorLineSGR() != "" {
		t.Error("cursor_line = false still tints the cursor line")
	}
}

// TestFind checks that / finds in the diff as the user types, with the file
// list still on the screen, and that in the file list it finds by name.
func TestFind(t *testing.T) {
	m, _ := newTestModel(t)
	m = press(t, m, "/", "x", " ", ":")
	p := &m.changes
	if m.mode != modeFind || !strings.Contains(ansi.Strip(p.lines[p.cur]), "x := 2") {
		t.Fatalf("/x : did not move to the match: mode %v, line %q", m.mode, ansi.Strip(p.lines[p.cur]))
	}
	if v := view(m); !strings.Contains(v, "Changes (1)") || !strings.Contains(v, "/ x :") {
		t.Errorf("the find hides the list or has no bar:\n%s", v)
	}
	if m = press(t, m, "enter"); m.mode != modeNormal || !m.find.active() {
		t.Errorf("enter: mode %v, find active %v", m.mode, m.find.active())
	}
	from := p.cur
	m = press(t, m, "esc", "home", "/", "q", "q", "q", "esc")
	if p.cur != 0 || m.find.active() {
		t.Errorf("esc after no match: cursor %d (was at %d before home), find %v", p.cur, from, m.find.active())
	}

	// In the list, the find selects a file by its name.
	m = press(t, m, "4", "tab", "/", "b", ".")
	if got := m.allFiles[m.allSel].Path; got != "b.go" {
		t.Errorf("/b. in the list selected %q, want b.go", got)
	}
	if !strings.Contains(view(m), "a.go") {
		t.Error("the find in the list hides the files that do not match")
	}
}

// TestDoubleClickWord checks that a double click on the code selects and
// copies the word under the pointer.
func TestDoubleClickWord(t *testing.T) {
	m, _ := newTestModel(t)
	p := &m.changes
	i := slices.IndexFunc(p.lines, func(l string) bool { return strings.Contains(ansi.Strip(l), "return x") })
	plain := ansi.Strip(p.lines[i])
	x := m.mainX() + gutter + ansi.StringWidth(plain[:strings.Index(plain, "return x")]) + 2
	y := screenY(t, m, i)
	m = click(t, m, x, y)
	m = click(t, m, x, y)
	if got := m.changes.selectedText(); got != "return" {
		t.Errorf("double click selected %q, want \"return\"", got)
	}
	if m.status != "copied 6 chars" {
		t.Errorf("status %q, want the copy", m.status)
	}
}

// TestFindPastScreen checks that the find sees the part of a line that the
// screen cuts off.
func TestFindPastScreen(t *testing.T) {
	m, dir := newTestModel(t)
	write(t, dir, "a.go", "package a\n\n// "+strings.Repeat("x", 300)+" needle\n")
	m.reload()
	if m = press(t, m, "/", "n", "e", "e", "d", "l", "e"); !m.find.active() {
		t.Error("the find does not see a match past the edge of the screen")
	}
}

// TestFindNarrow checks that a longer query looks only at the hits so far,
// and that a shorter one looks at all the lines again.
func TestFindNarrow(t *testing.T) {
	m, _ := newTestModel(t)
	m = press(t, m, "/", "r", "e")
	all := len(m.find.hits)
	if m = press(t, m, "z"); m.find.active() {
		t.Fatalf("/rez matches %v", m.find.hits)
	}
	if m = press(t, m, "bksp"); len(m.find.hits) != all || all == 0 {
		t.Errorf("backspace to /re: %d hits, want %d", len(m.find.hits), all)
	}
}

// TestFindListCut checks that a file that matches by its directory shows
// that it matches, even when the list cuts the directory off.
func TestFindListCut(t *testing.T) {
	m, dir := newTestModel(t)
	if err := os.MkdirAll(filepath.Join(dir, "tui"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "tui/a_long_name_of_a_file.go", "package tui\n")
	m.reload()
	m = press(t, m, "tab", "/", "t", "u", "i", "enter")
	lines := m.listLines(m.bodyHeight())
	i := slices.IndexFunc(lines, func(l string) bool { return strings.Contains(ansi.Strip(l), "…/a_long_name_of_a_file.go") })
	if i < 0 {
		t.Fatalf("the list does not cut the directory:\n%s", view(m))
	}
	if !strings.Contains(lines[i], findSGR+"…") {
		t.Errorf("the row of a match does not paint its \"…\": %q", lines[i])
	}
}

// TestFindStepAfterRender checks that n moves to a match after a new render
// moved the rows, and that it steps from the cursor.
func TestFindStepAfterRender(t *testing.T) {
	m, dir := newTestModel(t)
	m = press(t, m, "/", "r", "e", "t", "u", "r", "n", "enter")
	// An edit above the match moves it down.
	write(t, dir, "a.go", "package a\n\n// one\n// two\n// return\nfunc A() int {\n\tx := 2\n\treturn x\n}\n")
	m.reload()
	p := &m.changes
	for range 3 {
		m = press(t, m, "n")
		if got := ansi.Strip(p.lines[p.cur]); !strings.Contains(got, "return") {
			t.Fatalf("n moved to %q, want a line with return", got)
		}
	}
	m = press(t, m, "home", "n")
	if got := ansi.Strip(p.lines[p.cur]); !strings.Contains(got, "// return") {
		t.Errorf("n from the top moved to %q, want the first match", got)
	}
}

// TestFindStepScrolls checks that n and N scroll to a match that is off the
// screen at once, and do not wait for the next tick.
func TestFindStepScrolls(t *testing.T) {
	m, dir := newTestModel(t)
	var src strings.Builder
	for i := range 500 {
		if i%100 == 99 {
			src.WriteString("\tneedle()\n")
		} else {
			src.WriteString("\tx()\n")
		}
	}
	write(t, dir, "big.go", "package a\nfunc f() {\n"+src.String()+"}\n")
	m.reload()
	m.pickFile(1)
	m = press(t, m, "/", "n", "e", "e", "d", "l", "e", "enter")
	for _, k := range []string{"n", "n", "N"} {
		m = press(t, m, k)
		p := m.cur()
		if p.cur < p.top || p.cur >= p.top+m.bodyHeight() {
			t.Fatalf("after %s, the cursor is on row %d, off the screen that starts at row %d", k, p.cur, p.top)
		}
	}
}

// TestInputCursor checks that the real cursor is just after the text that
// the user types, wide runes too. An IME draws the text that it composes
// at the real cursor.
func TestInputCursor(t *testing.T) {
	long := strings.Repeat("abcdefghij", 13) // wider than the screen
	left := tea.KeyPressMsg{Code: tea.KeyLeft}
	tests := []struct {
		name string
		open []string
		typ  string
		left int    // presses of the left arrow after typ
		want string // the text just before the cursor
	}{
		{"comment box", []string{"]", "c"}, "日本", 0, "日本"},
		{"find bar", []string{"/"}, "日本", 0, "日本"},
		{"overlay", []string{":"}, "日本", 0, "日本"},
		{"long find query", []string{"/"}, long, 0, "abcdefghij"},
		{"scrolled overlay", []string{":"}, long, 0, "abcdefghij"},
		{"scrolled overlay, cursor moved left", []string{":"}, long, 13, "abcdefg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m, _ := newTestModel(t)
			m = press(t, m, tt.open...)
			m = press(t, m, strings.Split(tt.typ, "")...)
			for range tt.left {
				m = step(t, m, left)
			}
			checkCursorAfter(t, m, tt.want)
		})
	}
}

// TestInputCursorBelowComment opens the comment box on a line that has a
// comment, near the bottom of the screen. The box shows below the comment,
// and the screen scrolls so that the box shows.
func TestInputCursorBelowComment(t *testing.T) {
	newline := tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}
	for h := 10; h <= 20; h++ {
		m, _ := newTestModel(t)
		m = press(t, m, "|", "]", "v", "j", "c", "a")
		m = step(t, m, newline)
		m = press(t, m, "b")
		m = step(t, m, newline)
		m = press(t, m, "c", "enter")
		m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: h})
		m = press(t, m, "v", "c", "日", "本") // a selection makes a new comment
		if m.mode != modeComment || m.draft.editID != 0 {
			t.Fatalf("height %d: v c did not open a new comment", h)
		}
		checkCursorAfter(t, m, "日本")
	}
}

// checkCursorAfter checks that the real cursor of m is just after want.
func checkCursorAfter(t *testing.T, m model, want string) {
	t.Helper()
	c := m.View().Cursor
	if c == nil {
		t.Fatalf("no real cursor:\n%s", view(m))
	}
	lines := strings.Split(view(m), "\n")
	if c.Y >= len(lines) || c.X >= m.w || !strings.HasSuffix(ansi.Cut(lines[c.Y], 0, c.X), want) {
		t.Errorf("cursor at (%d, %d), not just after %q:\n%s", c.X, c.Y, want, view(m))
	}
}

// TestPatchScope checks that Options.Patch starts the viewer in the patch
// scope, and that without a patch the header hides the scope and P does
// nothing.
func TestPatchScope(t *testing.T) {
	m, _ := newTestModel(t)
	patch := []vcs.File{{Path: "x.txt", Status: vcs.StatusModified, Old: "a\n", New: "b\n"}}
	p := newModel(t.Context(), Options{Repo: m.repo, Patch: patch}, defaultConfig())
	p = step(t, p, tea.WindowSizeMsg{Width: 120, Height: 40})
	if h, _ := p.header(); p.scope != scopePatch || !strings.Contains(ansi.Strip(h), "patch") {
		t.Errorf("with a patch: scope %q, header %q; want patch in both", p.scope, h)
	}
	m = step(t, m, tea.WindowSizeMsg{Width: 120, Height: 40})
	if h, _ := m.header(); strings.Contains(ansi.Strip(h), "patch") {
		t.Errorf("without a patch, the header shows the patch scope: %q", h)
	}
	if m = press(t, m, "P"); m.scope == scopePatch {
		t.Error("without a patch, P chose the patch scope")
	}
}

// TestTheme checks that theme sets the diff colours, that diff_colors wins
// over it, and that an unknown theme is an error.
func TestTheme(t *testing.T) {
	c, err := parseConfig(`{"theme": "blood"}`)
	if err != nil {
		t.Fatal(err)
	}
	if a, d := c.diffColors(); a != themes["blood"].added || d != themes["blood"].deleted {
		t.Errorf("blood: diff colours %v %v", a, d)
	}
	c, err = parseConfig(`{"theme": "blood", "diff_colors": "ocean"}`)
	if err != nil {
		t.Fatal(err)
	}
	if a, _ := c.diffColors(); a != themes["ocean"].added {
		t.Errorf("diff_colors ocean over blood: added %v", a)
	}
	if a, d := defaultConfig().diffColors(); a != nil || d != nil {
		t.Errorf("terminal: diff colours %v %v, want nil", a, d)
	}
	// The screen takes the theme, and diff_colors "terminal" keeps only the
	// diff on the ANSI palette.
	t.Cleanup(func() { applyTheme(defaultConfig()) })
	for _, tt := range []struct {
		text        string
		add, cursor color.Color
	}{
		{`{"theme": "blood"}`, themes["blood"].added, themes["blood"].accent},
		{`{"theme": "blood", "diff_colors": "terminal"}`, lipgloss.Color("2"), themes["blood"].accent},
	} {
		c, err := parseConfig(tt.text)
		if err != nil {
			t.Fatal(err)
		}
		applyTheme(c)
		if got := addStyle.GetForeground(); got != tt.add {
			t.Errorf("%s: added %v, want %v", tt.text, got, tt.add)
		}
		if got := cursorStyle.GetForeground(); got != tt.cursor {
			t.Errorf("%s: cursor %v, want %v", tt.text, got, tt.cursor)
		}
		if got := headerStyle.GetForeground(); got != themes["blood"].header {
			t.Errorf("%s: header %v", tt.text, got)
		}
	}
	// Every theme has a name in the error messages, and every name a theme.
	if len(themeNames) != len(themes) {
		t.Errorf("%d theme names for %d themes", len(themeNames), len(themes))
	}
	for _, name := range themeNames {
		if _, ok := themes[name]; !ok {
			t.Errorf("theme name %q has no theme", name)
		}
	}
	for _, text := range []string{`{"theme": "monokai"}`, `{"diff_colors": "monokai"}`} {
		if _, err := parseConfig(text); !errorHas(err, "expected one of terminal, blood") {
			t.Errorf("%s: error %v", text, err)
		}
	}
}
