package hygiene

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"unicode/utf8"
)

// The post-land workflow lives in two places. The copy under ci/ is what this
// test reads; the live copy under .forgejo/workflows is committed by the
// operator, because the workflow-protect hook blocks an agent from pushing
// there. checkPostLandWorkflow reads the live path only when it already exists
// and requires the two to be byte-identical.
const (
	postLandCopyPath = "ci/post-land.workflow.yml"
	postLandLivePath = ".forgejo/workflows/post-land.yml"
)

// TestPostLandWorkflow pins the post-land workflow text checked into this
// repository. It cannot check merge_queue.post_land_status_context: that is a
// rig setting stored outside the repository, as it is for gastown.
func TestPostLandWorkflow(t *testing.T) {
	if err := checkPostLandWorkflow(os.DirFS(repoRoot(t))); err != nil {
		t.Fatalf("post-land workflow: %v", err)
	}
}

// TestPostLandWorkflowLiveCopy drives the byte-equality rule without touching
// the real .forgejo/workflows directory. It builds the two layouts in memory:
// an absent live copy is allowed, an identical one is allowed, and one that
// differs is an error.
func TestPostLandWorkflowLiveCopy(t *testing.T) {
	copyText, err := fs.ReadFile(os.DirFS(repoRoot(t)), postLandCopyPath)
	if err != nil {
		t.Fatalf("read %s: %v", postLandCopyPath, err)
	}
	differing := append(append([]byte(nil), copyText...), '\n')

	tests := []struct {
		name    string
		files   fstest.MapFS
		wantErr bool
	}{
		{
			name:  "live copy absent is allowed",
			files: fstest.MapFS{postLandCopyPath: {Data: copyText}},
		},
		{
			name: "identical live copy is allowed",
			files: fstest.MapFS{
				postLandCopyPath: {Data: copyText},
				postLandLivePath: {Data: append([]byte(nil), copyText...)},
			},
		},
		{
			name: "differing live copy is an error",
			files: fstest.MapFS{
				postLandCopyPath: {Data: copyText},
				postLandLivePath: {Data: differing},
			},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := checkPostLandWorkflow(tt.files)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("checkPostLandWorkflow passed, want an error")
				}
				return
			}
			if err != nil {
				t.Fatalf("checkPostLandWorkflow: %v", err)
			}
		})
	}
}

// TestPostLandWorkflowMutations is the red-without-the-rule set: each case
// changes one property the check exists to pin and requires the check to
// reject it.
func TestPostLandWorkflowMutations(t *testing.T) {
	source, err := fs.ReadFile(os.DirFS(repoRoot(t)), postLandCopyPath)
	if err != nil {
		t.Fatalf("read %s: %v", postLandCopyPath, err)
	}

	tests := []struct {
		name    string
		old     string
		new     string
		wantErr string
	}{
		{
			name:    "job key renamed",
			old:     "  check:\n",
			new:     "  gate:\n",
			wantErr: "one job named",
		},
		{
			name:    "second job added",
			old:     "jobs:\n  check:\n",
			new:     "jobs:\n  extra:\n    runs-on: ci-aux\n    steps:\n      - run: true\n  check:\n",
			wantErr: "one job named",
		},
		{
			name:    "run step removed",
			old:     "      - run: make gate\n",
			new:     "",
			wantErr: "make gate",
		},
		{
			name:    "concurrency block added",
			old:     "jobs:\n",
			new:     "concurrency:\n  group: post-land\n\njobs:\n",
			wantErr: "concurrency",
		},
		{
			name:    "workflow renamed",
			old:     "name: post-land\n",
			new:     "name: postland\n",
			wantErr: "name",
		},
		{
			name:    "runner changed",
			old:     "    runs-on: ci-aux\n",
			new:     "    runs-on: ubuntu-latest\n",
			wantErr: "runs-on",
		},
		{
			name:    "second branch added",
			old:     "branches: [main]",
			new:     "branches: [main, dev]",
			wantErr: "branches",
		},
		{
			name:    "second trigger added",
			old:     "on:\n  push:\n",
			new:     "on:\n  pull_request:\n  push:\n",
			wantErr: "trigger",
		},
		{
			name:    "secret reference added",
			old:     "      - run: make gate\n",
			new:     "      - run: make gate ${{ secrets.TOKEN }}\n",
			wantErr: "secret",
		},
		{
			name:    "checkout removed",
			old:     "      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262\n",
			new:     "",
			wantErr: "checkout",
		},
		{
			name:    "header no longer says human step",
			old:     "is a human step",
			new:     "is a step",
			wantErr: "human step",
		},
		{
			name:    "header drops the rig setting",
			old:     "merge_queue.post_land_status_context",
			new:     "the rig setting",
			wantErr: "merge_queue.post_land_status_context",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if !bytes.Contains(source, []byte(tt.old)) {
				t.Fatalf("mutation target %q not found in %s", tt.old, postLandCopyPath)
			}
			mutated := bytes.ReplaceAll(source, []byte(tt.old), []byte(tt.new))
			if bytes.Equal(mutated, source) {
				t.Fatalf("mutation did not change the file")
			}
			err := checkPostLandWorkflow(fstest.MapFS{postLandCopyPath: {Data: mutated}})
			if err == nil {
				t.Fatalf("checkPostLandWorkflow passed, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

// TestPostLandWorkflowRejectsMalformed drives the parser's refusal branches so
// an unrecognised shape can never pass as a healthy workflow.
func TestPostLandWorkflowRejectsMalformed(t *testing.T) {
	source, err := fs.ReadFile(os.DirFS(repoRoot(t)), postLandCopyPath)
	if err != nil {
		t.Fatalf("read %s: %v", postLandCopyPath, err)
	}
	start := bytes.Index(source, []byte("name: post-land"))
	if start < 0 {
		t.Fatalf("%s does not start a name line", postLandCopyPath)
	}
	headerOnly := source[:start]

	tests := []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{
			name:    "invalid UTF-8",
			data:    append(append([]byte(nil), source...), 0xff),
			wantErr: "UTF-8",
		},
		{
			name:    "tab in indentation",
			data:    bytes.ReplaceAll(source, []byte("  check:\n"), []byte("\tcheck:\n")),
			wantErr: "tab",
		},
		{
			name:    "duplicate top-level key",
			data:    append(append([]byte(nil), source...), []byte("name: post-land\n")...),
			wantErr: "duplicate",
		},
		{
			name:    "line that is not key-value",
			data:    append(append([]byte(nil), source...), []byte("garbage\n")...),
			wantErr: "expected key",
		},
		{
			name:    "empty list item",
			data:    bytes.ReplaceAll(source, []byte("branches: [main]"), []byte("branches:\n      -")),
			wantErr: "empty list item",
		},
		{
			name:    "nested block under a step",
			data:    bytes.ReplaceAll(source, []byte("      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262\n"), []byte("      - uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262\n        with:\n          fetch-depth: 1\n")),
			wantErr: "nested block",
		},
		{
			name:    "unexpected indent",
			data:    bytes.ReplaceAll(source, []byte("    steps:\n"), []byte("   steps:\n")),
			wantErr: "unexpected indent",
		},
		{
			name:    "header with no workflow",
			data:    headerOnly,
			wantErr: "empty",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if bytes.Equal(tt.data, source) {
				t.Fatalf("mutation did not change the file")
			}
			err := checkPostLandWorkflow(fstest.MapFS{postLandCopyPath: {Data: tt.data}})
			if err == nil {
				t.Fatalf("checkPostLandWorkflow passed, want an error")
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error = %v, want it to mention %q", err, tt.wantErr)
			}
		})
	}
}

// checkPostLandWorkflow validates the post-land workflow text at the root fsys
// and, when the operator has committed the live copy, requires it to match the
// copy byte for byte.
func checkPostLandWorkflow(fsys fs.FS) error {
	copyData, err := fs.ReadFile(fsys, postLandCopyPath)
	if err != nil {
		return fmt.Errorf("read %s: %w", postLandCopyPath, err)
	}
	if err := checkPostLandText(copyData); err != nil {
		return fmt.Errorf("%s: %w", postLandCopyPath, err)
	}
	liveData, err := fs.ReadFile(fsys, postLandLivePath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", postLandLivePath, err)
	}
	if !bytes.Equal(liveData, copyData) {
		return fmt.Errorf("%s differs from %s", postLandLivePath, postLandCopyPath)
	}
	return nil
}

// checkPostLandText makes the assertions on the workflow text. go.mod carries
// no direct YAML dependency, so it reads the file line by line and requires the
// small shape the workflow actually uses; anything it does not recognise is an
// error rather than a silent pass.
func checkPostLandText(data []byte) error {
	if !utf8.Valid(data) {
		return errors.New("not valid UTF-8")
	}
	if err := checkHeaderComment(data); err != nil {
		return err
	}
	lines, err := significantLines(data)
	if err != nil {
		return err
	}
	if err := checkNoCredentials(lines); err != nil {
		return err
	}
	if err := checkNoConcurrency(lines); err != nil {
		return err
	}
	if len(lines) == 0 {
		return errors.New("the workflow is empty")
	}
	if lines[0].indent != 0 {
		return fmt.Errorf("line %d: a top-level key must start at column 0", lines[0].no)
	}
	top, next, err := parseMap(lines, 0, 0)
	if err != nil {
		return err
	}
	if next != len(lines) {
		return fmt.Errorf("line %d: unexpected content", lines[next].no)
	}
	return checkWorkflowShape(top)
}

// checkHeaderComment requires the file to start with the comment block the
// bead asks for: it says the live copy is a human step and names the rig
// setting a rename would orphan.
func checkHeaderComment(data []byte) error {
	var block []string
	for _, raw := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			if len(block) == 0 {
				continue
			}
			break
		}
		if !strings.HasPrefix(trimmed, "#") {
			break
		}
		block = append(block, trimmed)
	}
	header := strings.Join(block, "\n")
	switch {
	case header == "":
		return errors.New("missing header comment")
	case !strings.Contains(header, "human step"):
		return errors.New("header comment must say changing the live copy is a human step")
	case !strings.Contains(header, "merge_queue.post_land_status_context"):
		return errors.New("header comment must name merge_queue.post_land_status_context")
	}
	return nil
}

// credentialWords reject a workflow step that reaches for a secret. They are
// matched on any significant line, so a credential cannot ride in a step whose
// shape the parser would otherwise reject first.
var credentialWords = []string{"secret", "password", "credential", "token", "api_key", "apikey"}

func checkNoCredentials(lines []wfLine) error {
	for _, ln := range lines {
		lower := strings.ToLower(ln.text)
		for _, word := range credentialWords {
			if strings.Contains(lower, word) {
				return fmt.Errorf("line %d: must not hold a secret or credential", ln.no)
			}
		}
	}
	return nil
}

func checkNoConcurrency(lines []wfLine) error {
	for _, ln := range lines {
		if strings.HasPrefix(ln.text, "concurrency:") {
			return fmt.Errorf("line %d: must not hold a concurrency block", ln.no)
		}
	}
	return nil
}

// wfLine is one significant line: blank lines and whole-line comments are
// dropped before parsing. A trailing comment is not supported and would stay
// in the value, where the shape checks reject it.
type wfLine struct {
	no     int
	indent int
	text   string
}

func significantLines(data []byte) ([]wfLine, error) {
	raw := strings.Split(string(data), "\n")
	lines := make([]wfLine, 0, len(raw))
	for i, line := range raw {
		if i == len(raw)-1 && line == "" {
			continue // the final newline does not start a line
		}
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		indent := 0
		for indent < len(line) && line[indent] == ' ' {
			indent++
		}
		if indent < len(line) && line[indent] == '\t' {
			return nil, fmt.Errorf("line %d: tab in indentation", i+1)
		}
		lines = append(lines, wfLine{no: i + 1, indent: indent, text: trimmed})
	}
	return lines, nil
}

type wfNode struct {
	key      string
	value    string
	line     int
	children []*wfNode
	list     []wfItem
}

type wfItem struct {
	line   int
	key    string
	value  string
	scalar string
}

// parseMap reads the mapping that starts at lines[i] and whose keys sit at
// indent, returning the position after it. A key followed by deeper lines owns
// either a nested mapping or a sequence.
func parseMap(lines []wfLine, i, indent int) ([]*wfNode, int, error) {
	var nodes []*wfNode
	seen := map[string]bool{}
	for i < len(lines) && lines[i].indent == indent {
		ln := lines[i]
		key, value, ok := splitKey(ln.text)
		if !ok {
			return nil, i, fmt.Errorf("line %d: expected key: value", ln.no)
		}
		if seen[key] {
			return nil, i, fmt.Errorf("line %d: duplicate key %q", ln.no, key)
		}
		seen[key] = true
		node := &wfNode{key: key, value: value, line: ln.no}
		i++
		if i < len(lines) && lines[i].indent > indent {
			childIndent := lines[i].indent
			var err error
			if isListItem(lines[i].text) {
				node.list, i, err = parseList(lines, i, childIndent)
			} else {
				node.children, i, err = parseMap(lines, i, childIndent)
			}
			if err != nil {
				return nil, i, err
			}
			if i < len(lines) && lines[i].indent > indent {
				return nil, i, fmt.Errorf("line %d: unexpected indent", lines[i].no)
			}
		}
		nodes = append(nodes, node)
	}
	return nodes, i, nil
}

func parseList(lines []wfLine, i, indent int) ([]wfItem, int, error) {
	var items []wfItem
	for i < len(lines) && lines[i].indent == indent && isListItem(lines[i].text) {
		ln := lines[i]
		content := strings.TrimSpace(strings.TrimPrefix(ln.text, "-"))
		item := wfItem{line: ln.no}
		if key, value, ok := splitKey(content); ok {
			item.key, item.value = key, value
		} else {
			if content == "" {
				return nil, i, fmt.Errorf("line %d: empty list item", ln.no)
			}
			item.scalar = content
		}
		i++
		if i < len(lines) && lines[i].indent > indent {
			return nil, i, fmt.Errorf("line %d: a list item must not hold a nested block", lines[i].no)
		}
		items = append(items, item)
	}
	return items, i, nil
}

func splitKey(s string) (key, value string, ok bool) {
	idx := strings.Index(s, ":")
	if idx < 0 {
		return "", "", false
	}
	key = strings.TrimSpace(s[:idx])
	if key == "" {
		return "", "", false
	}
	return key, strings.TrimSpace(s[idx+1:]), true
}

func isListItem(s string) bool {
	return s == "-" || strings.HasPrefix(s, "- ")
}

func findNode(nodes []*wfNode, key string) *wfNode {
	for _, n := range nodes {
		if n.key == key {
			return n
		}
	}
	return nil
}

// nodeList reads a sequence written either inline, as [a, b], or as block
// items. A plain scalar is not a list.
func nodeList(n *wfNode) ([]string, error) {
	if n.value != "" {
		vals, ok := parseFlowList(n.value)
		if !ok {
			return nil, fmt.Errorf("line %d: %q must be a list", n.line, n.key)
		}
		return vals, nil
	}
	var vals []string
	for _, item := range n.list {
		if item.scalar == "" {
			return nil, fmt.Errorf("line %d: %q must be a list of values", item.line, n.key)
		}
		vals = append(vals, item.scalar)
	}
	return vals, nil
}

func parseFlowList(value string) ([]string, bool) {
	value = strings.TrimSpace(value)
	if len(value) < 2 || value[0] != '[' || value[len(value)-1] != ']' {
		return nil, false
	}
	inner := strings.TrimSpace(value[1 : len(value)-1])
	if inner == "" {
		return nil, true
	}
	parts := strings.Split(inner, ",")
	vals := make([]string, 0, len(parts))
	for _, part := range parts {
		vals = append(vals, unquote(strings.TrimSpace(part)))
	}
	return vals, true
}

func unquote(s string) string {
	if len(s) >= 2 && (s[0] == '"' && s[len(s)-1] == '"' || s[0] == '\'' && s[len(s)-1] == '\'') {
		return s[1 : len(s)-1]
	}
	return s
}

// checkWorkflowShape asserts the one job, its runner, the push-to-main trigger,
// the default checkout and the make gate step.
func checkWorkflowShape(top []*wfNode) error {
	allowedTop := map[string]bool{"name": true, "on": true, "jobs": true}
	for _, n := range top {
		if !allowedTop[n.key] {
			return fmt.Errorf("line %d: unknown top-level key %q", n.line, n.key)
		}
	}

	name := findNode(top, "name")
	if name == nil {
		return errors.New("missing name")
	}
	if name.value != "post-land" || len(name.children) != 0 || len(name.list) != 0 {
		return fmt.Errorf(`line %d: name = %q, want "post-land"`, name.line, name.value)
	}

	on := findNode(top, "on")
	if on == nil {
		return errors.New("missing on")
	}
	if on.value != "" || len(on.list) != 0 || len(on.children) != 1 || on.children[0].key != "push" {
		return fmt.Errorf("line %d: the only trigger must be push", on.line)
	}
	push := on.children[0]
	if push.value != "" || len(push.list) != 0 || len(push.children) != 1 || push.children[0].key != "branches" {
		return fmt.Errorf("line %d: push must name branches only", push.line)
	}
	branches, err := nodeList(push.children[0])
	if err != nil {
		return err
	}
	if len(branches) != 1 || branches[0] != "main" {
		return fmt.Errorf("line %d: branches = %v, want only main", push.children[0].line, branches)
	}

	jobs := findNode(top, "jobs")
	if jobs == nil {
		return errors.New("missing jobs")
	}
	if jobs.value != "" || len(jobs.list) != 0 || len(jobs.children) != 1 || jobs.children[0].key != "check" {
		return fmt.Errorf("line %d: jobs must hold exactly one job named \"check\"", jobs.line)
	}
	check := jobs.children[0]
	allowedJob := map[string]bool{"runs-on": true, "steps": true}
	for _, n := range check.children {
		if !allowedJob[n.key] {
			return fmt.Errorf("line %d: unknown key %q in job check", n.line, n.key)
		}
	}

	runsOn := findNode(check.children, "runs-on")
	if runsOn == nil || runsOn.value != "ci-aux" {
		return fmt.Errorf("line %d: job check must set runs-on: ci-aux", check.line)
	}

	steps := findNode(check.children, "steps")
	if steps == nil || steps.value != "" || len(steps.children) != 0 {
		return fmt.Errorf("line %d: job check must hold a steps list", check.line)
	}
	checkouts, runs := 0, 0
	for _, item := range steps.list {
		switch item.key {
		case "uses":
			if !strings.HasPrefix(item.value, "actions/checkout@") {
				return fmt.Errorf("line %d: the only uses step must be a default actions/checkout", item.line)
			}
			checkouts++
		case "run":
			if item.value != "make gate" {
				return fmt.Errorf("line %d: run = %q, want make gate", item.line, item.value)
			}
			runs++
		default:
			return fmt.Errorf("line %d: unsupported step shape", item.line)
		}
	}
	if checkouts != 1 {
		return fmt.Errorf("line %d: job check needs exactly one checkout step, found %d", check.line, checkouts)
	}
	if runs != 1 {
		return fmt.Errorf("line %d: job check needs exactly one make gate step, found %d", check.line, runs)
	}
	return nil
}
