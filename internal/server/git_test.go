package server

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/1984vc/1984-stache/internal/auth"
	"github.com/1984vc/1984-stache/internal/buckets"
	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/gitrepo"
	"github.com/1984vc/1984-stache/internal/state"
)

func runGitCmd(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_TERMINAL_PROMPT=0",
		"GIT_AUTHOR_NAME=Alice",
		"GIT_AUTHOR_EMAIL=alice@example.com",
		"GIT_COMMITTER_NAME=Alice",
		"GIT_COMMITTER_EMAIL=alice@example.com",
	)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		t.Fatalf("git %s failed: %v\n%s", strings.Join(args, " "), err, out.String())
	}
	return out.String()
}

func TestGitFolderClonePushAndBranchBrowse(t *testing.T) {
	if !gitrepo.Available() {
		t.Skip("git binary unavailable")
	}

	dataDir := t.TempDir()
	authStore, err := auth.Open(filepath.Join(dataDir, ".stache", "app.db"), "test-secret-0123456789abcdef0123456789abcdef")
	if err != nil {
		t.Fatalf("auth.Open: %v", err)
	}
	defer authStore.Close()

	bm, err := buckets.New(dataDir, true)
	if err != nil {
		t.Fatalf("buckets.New: %v", err)
	}
	if _, err := bm.Create(buckets.CreateInput{
		Slug:   "sim",
		Title:  "Sim",
		Admins: &buckets.Admins{Emails: []string{"alice@example.com"}},
	}, ""); err != nil {
		t.Fatalf("bm.Create: %v", err)
	}

	sc := state.NewCache()
	defer sc.CloseAll()

	ts := httptest.NewUnstartedServer(nil)
	origin := "http://" + ts.Listener.Addr().String()
	cfg := config.Config{
		Listen:        "127.0.0.1:0",
		PublicOrigin:  origin,
		ContentOrigin: origin,
		AdminEmails:   []string{"alice@example.com"},
		DataDir:       dataDir,
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("cfg.Validate: %v", err)
	}
	ah := auth.NewHandler(cfg, authStore)
	srv := New(cfg, bm, sc, ah)
	ts.Config.Handler = srv
	ts.Start()
	defer ts.Close()

	// Mint full and read-only tokens for Alice.
	fullTok, _, err := authStore.CreateToken(t.Context(), "dev", auth.Principal{
		Email: "alice@example.com",
		Name:  "Alice",
		Sub:   "alice",
	}, "full", 0)
	if err != nil {
		t.Fatalf("CreateToken full: %v", err)
	}
	roTok, _, err := authStore.CreateToken(t.Context(), "ro", auth.Principal{
		Email: "alice@example.com",
		Name:  "Alice",
		Sub:   "alice",
	}, "readonly", 0)
	if err != nil {
		t.Fatalf("CreateToken ro: %v", err)
	}
	otherPathTok, _, err := authStore.CreateTokenScoped(t.Context(), "other", auth.Principal{
		Email: "alice@example.com",
		Name:  "Alice",
		Sub:   "alice",
	}, "full", "sim", "/notes", 0)
	if err != nil {
		t.Fatalf("CreateTokenScoped: %v", err)
	}

	// Put a note outside the repo and a README inside /robot/code.
	b := bm.Get("sim")
	if _, err := b.Store.WriteFile("robot/notes/plan.md", []byte("# Plan\n"), ""); err != nil {
		t.Fatalf("WriteFile note: %v", err)
	}
	if _, err := b.Store.WriteFile("robot/code/README.md", []byte("# Robot Code\n"), ""); err != nil {
		t.Fatalf("WriteFile readme: %v", err)
	}

	// Initialize /robot/code as a Git folder via POST /api/git/init.
	initReq, _ := http.NewRequest("POST", ts.URL+"/api/git/init", strings.NewReader(`{"bucket":"sim","path":"/robot/code"}`))
	initReq.Header.Set("Authorization", "Bearer "+fullTok)
	initReq.Header.Set("Content-Type", "application/json")
	initResp, err := http.DefaultClient.Do(initReq)
	if err != nil {
		t.Fatalf("POST /api/git/init: %v", err)
	}
	defer initResp.Body.Close()
	if initResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/git/init status %d", initResp.StatusCode)
	}
	var initData struct {
		OK         bool   `json:"ok"`
		IsRepo     bool   `json:"isRepo"`
		RepoPath   string `json:"repoPath"`
		CloneURL   string `json:"cloneUrl"`
		HeadBranch string `json:"headBranch"`
	}
	if err := json.NewDecoder(initResp.Body).Decode(&initData); err != nil {
		t.Fatalf("decode init: %v", err)
	}
	if !initData.OK || !initData.IsRepo || initData.RepoPath != "/robot/code" || initData.HeadBranch != "main" {
		t.Fatalf("unexpected init response: %+v", initData)
	}

	// Unauthenticated git info/refs must challenge with Basic auth.
	unauthResp, err := http.Get(initData.CloneURL + "/info/refs?service=git-upload-pack")
	if err != nil {
		t.Fatalf("unauth info/refs: %v", err)
	}
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized || !strings.Contains(unauthResp.Header.Get("WWW-Authenticate"), "Basic") {
		t.Fatalf("expected 401 Basic challenge, got %d %q", unauthResp.StatusCode, unauthResp.Header.Get("WWW-Authenticate"))
	}

	// Path-scoped token for /notes must be rejected from /robot/code.
	wrongScopeReq, _ := http.NewRequest("GET", initData.CloneURL+"/info/refs?service=git-upload-pack", nil)
	wrongScopeReq.SetBasicAuth("x-token", otherPathTok)
	wrongScopeResp, err := http.DefaultClient.Do(wrongScopeReq)
	if err != nil {
		t.Fatalf("wrong scope info/refs: %v", err)
	}
	wrongScopeResp.Body.Close()
	if wrongScopeResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-scope token, got %d", wrongScopeResp.StatusCode)
	}

	// Read-only token can fetch info/refs for upload-pack, but not receive-pack.
	roFetchReq, _ := http.NewRequest("GET", initData.CloneURL+"/info/refs?service=git-upload-pack", nil)
	roFetchReq.SetBasicAuth("x-token", roTok)
	roFetchResp, err := http.DefaultClient.Do(roFetchReq)
	if err != nil {
		t.Fatalf("ro upload-pack: %v", err)
	}
	roFetchResp.Body.Close()
	if roFetchResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for ro upload-pack, got %d", roFetchResp.StatusCode)
	}
	roPushReq, _ := http.NewRequest("GET", initData.CloneURL+"/info/refs?service=git-receive-pack", nil)
	roPushReq.SetBasicAuth("x-token", roTok)
	roPushResp, err := http.DefaultClient.Do(roPushReq)
	if err != nil {
		t.Fatalf("ro receive-pack: %v", err)
	}
	roPushResp.Body.Close()
	if roPushResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for ro receive-pack, got %d", roPushResp.StatusCode)
	}

	// Clone using real `git clone` with HTTP Basic auth (token as password).
	authedCloneURL := strings.Replace(initData.CloneURL, "http://", "http://x-token:"+fullTok+"@", 1)
	workDir := t.TempDir()
	cloneDir := filepath.Join(workDir, "code")
	runGitCmd(t, workDir, "clone", authedCloneURL, cloneDir)

	gotReadme, err := os.ReadFile(filepath.Join(cloneDir, "README.md"))
	if err != nil || string(gotReadme) != "# Robot Code\n" {
		t.Fatalf("cloned README.md mismatch: %q %v", string(gotReadme), err)
	}

	// Push a commit to main and verify Stache's on-disk working tree updates immediately.
	if err := os.WriteFile(filepath.Join(cloneDir, "main.py"), []byte("print('hello sim')\n"), 0o644); err != nil {
		t.Fatalf("write main.py: %v", err)
	}
	runGitCmd(t, cloneDir, "add", "main.py")
	runGitCmd(t, cloneDir, "commit", "-m", "add main.py")
	runGitCmd(t, cloneDir, "push", "origin", "main")

	diskBytes, err := b.Store.ReadFile("robot/code/main.py")
	if err != nil || string(diskBytes) != "print('hello sim')\n" {
		t.Fatalf("pushed file not reflected on disk: %q %v", string(diskBytes), err)
	}

	// Push a feature branch with a new file and browse it via /api/git/info, /api/git/list, /api/git/file.
	runGitCmd(t, cloneDir, "checkout", "-b", "feat/ik")
	if err := os.MkdirAll(filepath.Join(cloneDir, "kinematics"), 0o755); err != nil {
		t.Fatalf("mkdir kinematics: %v", err)
	}
	if err := os.WriteFile(filepath.Join(cloneDir, "kinematics", "solver.py"), []byte("def solve(): return 42\n"), 0o644); err != nil {
		t.Fatalf("write solver.py: %v", err)
	}
	runGitCmd(t, cloneDir, "add", "kinematics/solver.py")
	runGitCmd(t, cloneDir, "commit", "-m", "add ik solver")
	runGitCmd(t, cloneDir, "push", "origin", "feat/ik")

	// Main working tree should NOT have kinematics/solver.py.
	if _, err := b.Store.ReadFile("robot/code/kinematics/solver.py"); err == nil {
		t.Fatalf("feature branch file leaked into main working tree")
	}

	// /api/git/info should list both main and feat/ik.
	infoReq, _ := http.NewRequest("GET", ts.URL+"/api/git/info?bucket=sim&path=/robot/code", nil)
	infoReq.Header.Set("Authorization", "Bearer "+fullTok)
	infoResp, err := http.DefaultClient.Do(infoReq)
	if err != nil {
		t.Fatalf("GET /api/git/info: %v", err)
	}
	defer infoResp.Body.Close()
	var infoData struct {
		IsRepo     bool                 `json:"isRepo"`
		HeadBranch string               `json:"headBranch"`
		Branches   []gitrepo.BranchInfo `json:"branches"`
	}
	if err := json.NewDecoder(infoResp.Body).Decode(&infoData); err != nil {
		t.Fatalf("decode info: %v", err)
	}
	if !infoData.IsRepo || infoData.HeadBranch != "main" || len(infoData.Branches) != 2 {
		t.Fatalf("unexpected git info: %+v", infoData)
	}

	// /api/git/list on feat/ik shows kinematics/.
	listReq, _ := http.NewRequest("GET", ts.URL+"/api/git/list?bucket=sim&path=/robot/code&ref=feat/ik", nil)
	listReq.Header.Set("Authorization", "Bearer "+fullTok)
	listResp, err := http.DefaultClient.Do(listReq)
	if err != nil {
		t.Fatalf("GET /api/git/list: %v", err)
	}
	defer listResp.Body.Close()
	var listData struct {
		Entries []gitrepo.TreeEntry `json:"entries"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listData); err != nil {
		t.Fatalf("decode list: %v", err)
	}
	foundKin := false
	for _, e := range listData.Entries {
		if e.Name == "kinematics" && e.IsDir && e.Path == "/robot/code/kinematics" {
			foundKin = true
		}
	}
	if !foundKin {
		t.Fatalf("kinematics dir missing on feat/ik: %+v", listData.Entries)
	}

	// /api/git/file on feat/ik reads kinematics/solver.py.
	fileReq, _ := http.NewRequest("GET", ts.URL+"/api/git/file?bucket=sim&path=/robot/code/kinematics/solver.py&ref=feat/ik", nil)
	fileReq.Header.Set("Authorization", "Bearer "+fullTok)
	fileResp, err := http.DefaultClient.Do(fileReq)
	if err != nil {
		t.Fatalf("GET /api/git/file: %v", err)
	}
	defer fileResp.Body.Close()
	var fileBuf bytes.Buffer
	_, _ = fileBuf.ReadFrom(fileResp.Body)
	if fileResp.StatusCode != http.StatusOK || fileBuf.String() != "def solve(): return 42\n" {
		t.Fatalf("unexpected branch file response: %d %q", fileResp.StatusCode, fileBuf.String())
	}

	// /robot/notes is outside the repo, so /api/git/info should report isRepo: false.
	notesReq, _ := http.NewRequest("GET", ts.URL+"/api/git/info?bucket=sim&path=/robot/notes", nil)
	notesReq.Header.Set("Authorization", "Bearer "+fullTok)
	notesResp, err := http.DefaultClient.Do(notesReq)
	if err != nil {
		t.Fatalf("GET /api/git/info notes: %v", err)
	}
	defer notesResp.Body.Close()
	var notesInfo struct {
		IsRepo bool `json:"isRepo"`
	}
	if err := json.NewDecoder(notesResp.Body).Decode(&notesInfo); err != nil {
		t.Fatalf("decode notes info: %v", err)
	}
	if notesInfo.IsRepo {
		t.Fatalf("expected /robot/notes to not be a git repo")
	}
}
