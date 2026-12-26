// Copyright 2026 — see LICENSE file for terms.
package engine

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.pennock.tech/aifr/pkg/protocol"
)

// runGit runs the real git, so that these tests check go-git's reading of
// repositories which it did not write itself.
func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=test@example.com",
		"GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=test@example.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// initObjectFormatRepo creates a two-commit repository with an annotated
// tag, skipping the test if git is missing or lacks the object format.
func initObjectFormatRepo(t *testing.T, format string) string {
	t.Helper()
	dir := t.TempDir()
	if err := exec.Command("git", "init", "-q", "--object-format="+format, dir).Run(); err != nil {
		t.Skipf("git cannot create a %s repository: %v", format, err)
	}
	runGit(t, dir, "symbolic-ref", "HEAD", "refs/heads/main")

	write := func(name, content string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	big := strings.Repeat("a line of text\n", 2000)
	write("src/big.txt", big)
	runGit(t, dir, "add", ".")
	runGit(t, dir, "commit", "-q", "-m", "first")
	write("src/big.txt", big+"changed\n")
	runGit(t, dir, "commit", "-q", "-a", "-m", "second")
	runGit(t, dir, "tag", "-a", "-m", "v1", "v1")
	return dir
}

func TestGitObjectFormats(t *testing.T) {
	for _, tt := range []struct {
		format string
		hexLen int
	}{
		{"sha1", 40},
		{"sha256", 64},
	} {
		for _, packed := range []bool{false, true} {
			name := tt.format + "/loose"
			if packed {
				name = tt.format + "/packed"
			}
			t.Run(name, func(t *testing.T) {
				dir := initObjectFormatRepo(t, tt.format)
				if packed {
					runGit(t, dir, "gc", "-q")
				}
				testObjectFormatRepo(t, dir, tt.hexLen)
			})
		}
	}
}

func testObjectFormatRepo(t *testing.T, dir string, hexLen int) {
	eng := newTestEngine(t, dir)
	head := runGit(t, dir, "rev-parse", "HEAD")
	first := runGit(t, dir, "rev-parse", "HEAD~1")
	tag := runGit(t, dir, "rev-parse", "v1")
	blob := runGit(t, dir, "rev-parse", "HEAD:src/big.txt")
	if len(head) != hexLen {
		t.Fatalf("test repository has %d-digit hashes, want %d", len(head), hexLen)
	}

	// Refs, full and abbreviated hashes, and tag objects all resolve.
	for ref, want := range map[string]string{
		"HEAD": head, "main": head, "v1": head, "HEAD~1": first,
		head: head, head[:9]: head, first[:9]: first, tag: head,
	} {
		resp, err := eng.RevParse(dir, ref)
		if err != nil {
			t.Errorf("RevParse(%q): %v", ref, err)
			continue
		}
		if resp.Hash != want {
			t.Errorf("RevParse(%q) = %s, want %s", ref, resp.Hash, want)
		}
	}

	read, err := eng.GitRead(dir+":"+head[:9]+":src/big.txt", ReadParams{})
	if err != nil {
		t.Fatal(err)
	}
	if read.ObjectHash != blob || read.RefResolved != head {
		t.Errorf("GitRead hashes = %s, %s; want %s, %s", read.ObjectHash, read.RefResolved, blob, head)
	}
	want, err := os.ReadFile(filepath.Join(dir, "src/big.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if read.Chunk.Data != string(want) {
		t.Errorf("GitRead returned %d bytes which differ from the %d on disk", len(read.Chunk.Data), len(want))
	}

	list, err := eng.GitList(dir + ":HEAD:src")
	if err != nil {
		t.Fatal(err)
	}
	if len(list.Entries) != 1 || list.Entries[0].ObjectHash != blob {
		t.Errorf("GitList entries = %+v, want one with hash %s", list.Entries, blob)
	}

	log, err := eng.Log(dir, "HEAD", LogParams{Verbose: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(log.Entries) != 2 {
		t.Fatalf("Log returned %d entries, want 2", len(log.Entries))
	}
	newest := log.Entries[0]
	if newest.Hash != head || !slices.Equal(newest.ParentHashes, []string{first}) ||
		!slices.Equal(newest.FilesChanged, []string{"src/big.txt"}) {
		t.Errorf("Log newest entry = %+v, want %s with parent %s", newest, head, first)
	}

	refs, err := eng.Refs(dir, false, false, false)
	if err != nil {
		t.Fatal(err)
	}
	wantRefs := []protocol.GitRef{
		{Name: "main", Type: "branch", Hash: head},
		{Name: "v1", Type: "tag", Hash: tag},
	}
	if !slices.Equal(refs.Refs, wantRefs) {
		t.Errorf("Refs = %+v, want %+v", refs.Refs, wantRefs)
	}

	reflog, err := eng.Reflog(dir, "HEAD", ReflogParams{})
	if err != nil {
		t.Fatal(err)
	}
	if len(reflog.Entries) != 2 || reflog.Entries[0].NewHash != head || reflog.Entries[0].OldHash != first {
		t.Errorf("Reflog entries = %+v, want 2 with newest %s", reflog.Entries, head)
	}
}

func TestRefsSorted(t *testing.T) {
	dir := initObjectFormatRepo(t, "sha1")
	for _, name := range []string{"zeta", "alpha", "mid/b", "mid/a"} {
		runGit(t, dir, "branch", name)
	}
	resp, err := newTestEngine(t, dir).Refs(dir, true, false, false)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range resp.Refs {
		got = append(got, r.Name)
	}
	if want := []string{"alpha", "main", "mid/a", "mid/b", "zeta"}; !slices.Equal(got, want) {
		t.Errorf("Refs order = %v, want %v", got, want)
	}
}
