package mcp

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/1984vc/1984-stache/internal/config"
	"github.com/1984vc/1984-stache/internal/lua"
	"github.com/1984vc/1984-stache/internal/search"
	"github.com/1984vc/1984-stache/internal/sqlitefs"
	"github.com/1984vc/1984-stache/internal/state"
	"github.com/1984vc/1984-stache/internal/store"
)

type Actor struct {
	Email   string
	Name    string
	IsAdmin bool
}

type BearerAuthenticator func(r *http.Request) *Actor

type Handler struct {
	cfg        config.Config
	store      *store.Store
	stateCache *state.StoreCache
	authFn     BearerAuthenticator
}

func New(cfg config.Config, st *store.Store, stateCache *state.StoreCache, authFn BearerAuthenticator) *Handler {
	return &Handler{
		cfg:        cfg,
		store:      st,
		stateCache: stateCache,
		authFn:     authFn,
	}
}

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}

	var actor *Actor
	if h.authFn != nil {
		actor = h.authFn(r)
	}
	if actor == nil {
		w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer resource_metadata="%s/.well-known/oauth-protected-resource"`, h.cfg.PublicOrigin))
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unauthorized", "message": "Bearer token required for /mcp."})
		return
	}
	if !actor.IsAdmin {
		writeJSON(w, http.StatusForbidden, map[string]string{"error": "forbidden", "message": "Admin access required for /mcp."})
		return
	}

	var req rpcRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			Error:   &rpcError{Code: -32700, Message: "parse error"},
		})
		return
	}

	// Notifications have no ID -> 202 Accepted.
	if req.ID == nil && strings.HasPrefix(req.Method, "notifications/") {
		w.WriteHeader(http.StatusAccepted)
		return
	}

	switch req.Method {
	case "initialize":
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2025-03-26",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "stache", "version": "0.2.0"},
				"instructions":    "Stache is a regular filesystem with whole-subtree directory shares. Use ls/stat/read_file/write_file/edit_file/glob_files/grep_files for everyday edits, sqlite_query/sqlite_exec for SQLite database files in the filesystem, run_lua for transactional multi-file or CSV/JSON/SQLite transforms, and share_directory/update_share/unshare_directory to publish directories. Per-stache access and settings live in the hidden .stache/share.json file (readable by admins).",
			},
		})
	case "ping":
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}})
	case "tools/list":
		writeJSON(w, http.StatusOK, rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": toolDefinitions()}})
	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			writeJSON(w, http.StatusOK, rpcResponse{
				JSONRPC: "2.0", ID: req.ID,
				Error: &rpcError{Code: -32602, Message: "invalid params"},
			})
			return
		}
		res, isErr := h.callTool(r.Context(), actor, params.Name, params.Arguments)
		rawText, _ := json.MarshalIndent(res, "", "  ")
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{{"type": "text", "text": string(rawText)}},
				"isError": isErr,
			},
		})
	default:
		writeJSON(w, http.StatusOK, rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		})
	}
}

func (h *Handler) callTool(ctx context.Context, actor *Actor, name string, rawArgs json.RawMessage) (any, bool) {
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage(`{}`)
	}
	fail := func(err error) (any, bool) {
		var ce *store.ConflictError
		if errors.As(err, &ce) {
			return map[string]any{
				"error":    "conflict",
				"message":  ce.Error(),
				"path":     "/" + ce.Path,
				"expected": ce.Expected,
				"actual":   ce.Actual,
			}, true
		}
		return map[string]any{"error": err.Error()}, true
	}

	switch name {
	case "ls":
		var a struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		entries, err := h.store.ListAdmin(a.Path)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"path": apiPath(a.Path), "entries": entries}, false

	case "stat":
		var a struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		st, err := h.store.StatAdmin(a.Path)
		if err != nil {
			return fail(err)
		}
		return st, false

	case "mkdir":
		var a struct {
			Path string `json:"path"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if err := h.store.MkdirAll(a.Path); err != nil {
			return fail(err)
		}
		return map[string]any{"created": true, "path": apiPath(a.Path)}, false

	case "mv":
		var a struct {
			From string `json:"from"`
			To   string `json:"to"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if err := h.store.Move(a.From, a.To); err != nil {
			return fail(err)
		}
		return map[string]any{"moved": true, "from": apiPath(a.From), "to": apiPath(a.To)}, false

	case "cp":
		var a struct {
			From      string `json:"from"`
			To        string `json:"to"`
			Recursive bool   `json:"recursive"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if err := h.store.Copy(a.From, a.To, a.Recursive); err != nil {
			return fail(err)
		}
		return map[string]any{"copied": true, "from": apiPath(a.From), "to": apiPath(a.To)}, false

	case "rm":
		var a struct {
			Path      string `json:"path"`
			Recursive bool   `json:"recursive"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if err := h.store.Delete(a.Path, a.Recursive); err != nil {
			return fail(err)
		}
		return map[string]any{"deleted": true, "path": apiPath(a.Path)}, false

	case "read_file":
		var a struct {
			Path   string `json:"path"`
			Offset int    `json:"offset"`
			Limit  int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		data, err := h.store.ReadFileAdmin(a.Path)
		if err != nil {
			return fail(err)
		}
		st, _ := h.store.StatAdmin(a.Path)
		lines := strings.Split(string(data), "\n")
		total := len(lines)
		start := 0
		if a.Offset > 1 {
			start = a.Offset - 1
		}
		if start > total {
			start = total
		}
		end := total
		if a.Limit > 0 && start+a.Limit < end {
			end = start + a.Limit
		}
		return map[string]any{
			"path":       st.Path,
			"sha256":     st.SHA256,
			"size":       st.Size,
			"totalLines": total,
			"offset":     start + 1,
			"content":    strings.Join(lines[start:end], "\n"),
		}, false

	case "write_file":
		var a struct {
			Path           string  `json:"path"`
			Content        string  `json:"content"`
			ExpectedSHA256 *string `json:"expected_sha256"`
			CreateOnly     bool    `json:"create_only"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		st, err := h.store.WriteFileCAS(a.Path, []byte(a.Content), "", a.ExpectedSHA256, a.CreateOnly)
		if err != nil {
			return fail(err)
		}
		return st, false

	case "edit_file":
		var a struct {
			Path           string  `json:"path"`
			OldText        string  `json:"old_text"`
			NewText        string  `json:"new_text"`
			ReplaceAll     bool    `json:"replace_all"`
			ExpectedSHA256 *string `json:"expected_sha256"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if a.OldText == "" {
			return fail(errors.New("old_text is required"))
		}
		tx := h.store.BeginTx()
		if a.ExpectedSHA256 != nil {
			if err := tx.ExpectSHA256(a.Path, *a.ExpectedSHA256); err != nil {
				return fail(err)
			}
		}
		raw, err := tx.ReadFile(a.Path)
		if err != nil {
			return fail(err)
		}
		text := string(raw)
		count := strings.Count(text, a.OldText)
		if count == 0 {
			return fail(errors.New("old_text not found in file"))
		}
		if count > 1 && !a.ReplaceAll {
			return fail(fmt.Errorf("old_text matched %d times; provide more context or set replace_all=true", count))
		}
		var updated string
		if a.ReplaceAll {
			updated = strings.ReplaceAll(text, a.OldText, a.NewText)
		} else {
			updated = strings.Replace(text, a.OldText, a.NewText, 1)
		}
		if err := tx.WriteFile(a.Path, []byte(updated)); err != nil {
			return fail(err)
		}
		stats, err := tx.Commit()
		if err != nil {
			return fail(err)
		}
		return map[string]any{"replacements": count, "file": stats[0]}, false

	case "glob_files":
		var a struct {
			Pattern string `json:"pattern"`
			Path    string `json:"path"`
			Limit   int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		matches, err := search.Glob(h.store, a.Path, a.Pattern, a.Limit)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"matches": matches}, false

	case "grep_files":
		var a struct {
			Pattern       string `json:"pattern"`
			Path          string `json:"path"`
			Include       string `json:"include"`
			CaseSensitive *bool  `json:"case_sensitive"`
			Literal       bool   `json:"literal"`
			Limit         int    `json:"limit"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		cs := true
		if a.CaseSensitive != nil {
			cs = *a.CaseSensitive
		}
		matches, truncated, err := search.Grep(ctx, h.store, search.GrepOptions{
			Pattern:       a.Pattern,
			BasePath:      a.Path,
			Include:       a.Include,
			CaseSensitive: cs,
			Literal:       a.Literal,
			Limit:         a.Limit,
		})
		if err != nil {
			return fail(err)
		}
		return map[string]any{"matches": matches, "truncated": truncated}, false

	case "run_lua":
		var a struct {
			Code      string `json:"code"`
			DryRun    bool   `json:"dry_run"`
			TimeoutMS int    `json:"timeout_ms"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		if strings.TrimSpace(a.Code) == "" {
			return fail(errors.New("code is required"))
		}
		res, err := lua.Run(ctx, h.store, a.Code, lua.Options{
			DryRun:  a.DryRun,
			Timeout: time.Duration(a.TimeoutMS) * time.Millisecond,
		})
		if err != nil {
			return fail(err)
		}
		return res, false

	case "sqlite_query":
		var a struct {
			Path    string `json:"path"`
			SQL     string `json:"sql"`
			Params  []any  `json:"params"`
			MaxRows int    `json:"max_rows"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		res, err := sqlitefs.Query(ctx, h.store, a.Path, a.SQL, a.Params, a.MaxRows)
		if err != nil {
			return fail(err)
		}
		return res, false

	case "sqlite_exec":
		var a struct {
			Path           string  `json:"path"`
			SQL            string  `json:"sql"`
			Params         []any   `json:"params"`
			Create         bool    `json:"create"`
			ExpectedSHA256 *string `json:"expected_sha256"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		res, err := sqlitefs.Exec(ctx, h.store, a.Path, a.SQL, a.Params, a.Create, a.ExpectedSHA256)
		if err != nil {
			return fail(err)
		}
		return res, false

	case "share_directory":
		var a struct {
			Path string `json:"path"`
			store.ShareInput
		}
		_ = json.Unmarshal(rawArgs, &a)
		sh, created, err := h.store.ShareDirectory(a.Path, a.ShareInput, actor.Email)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": sh, "path": apiPath(sh.Path), "url": h.cfg.PublicOrigin + "/s/" + sh.Slug + "/", "created": created}, false

	case "update_share":
		var a struct {
			Slug string `json:"slug"`
			store.ShareInput
		}
		_ = json.Unmarshal(rawArgs, &a)
		sh, err := h.store.UpdateShare(a.Slug, a.ShareInput, actor.Email)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"share": sh, "path": apiPath(sh.Path), "url": h.cfg.PublicOrigin + "/s/" + sh.Slug + "/"}, false

	case "get_share":
		var a struct {
			Slug string `json:"slug"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		sh := h.store.ResolveShare(a.Slug)
		if sh == nil {
			return fail(store.ErrNotFound)
		}
		return map[string]any{"share": sh, "path": apiPath(sh.Path), "url": h.cfg.PublicOrigin + "/s/" + sh.Slug + "/"}, false

	case "list_shares":
		shares := h.store.Shares()
		out := make([]map[string]any, 0, len(shares))
		for _, sh := range shares {
			out = append(out, map[string]any{
				"slug":   sh.Slug,
				"path":   apiPath(sh.Path),
				"title":  sh.Title,
				"public": sh.Access.Public,
				"url":    h.cfg.PublicOrigin + "/s/" + sh.Slug + "/",
			})
		}
		return map[string]any{"shares": out}, false

	case "unshare_directory":
		var a struct {
			Slug string `json:"slug"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		sh, err := h.store.Unshare(a.Slug)
		if err != nil {
			return fail(err)
		}
		return map[string]any{"unshared": true, "slug": sh.Slug, "path": apiPath(sh.Path)}, false

	case "get_state", "put_state", "patch_state", "reset_state":
		var a struct {
			Slug    string          `json:"slug"`
			Value   json.RawMessage `json:"value"`
			Patch   json.RawMessage `json:"patch"`
			IfMatch *int            `json:"if_match"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		sh := h.store.ResolveShare(a.Slug)
		if sh == nil {
			return fail(store.ErrNotFound)
		}
		st, err := h.stateCache.Get(h.store.StateDBPath(sh))
		if err != nil {
			return fail(err)
		}
		switch name {
		case "get_state":
			doc, err := st.Get(ctx)
			if err != nil {
				return fail(err)
			}
			return doc, false
		case "put_state":
			doc, err := st.Put(ctx, string(a.Value), actor.Email, a.IfMatch)
			if err != nil {
				return fail(err)
			}
			return doc, false
		case "patch_state":
			doc, err := st.Patch(ctx, string(a.Patch), actor.Email, a.IfMatch)
			if err != nil {
				return fail(err)
			}
			return doc, false
		default:
			doc, err := st.Reset(ctx, actor.Email)
			if err != nil {
				return fail(err)
			}
			return doc, false
		}

	case "list_comments", "add_comment", "resolve_comment":
		var a struct {
			Slug     string `json:"slug"`
			ID       string `json:"id"`
			File     string `json:"file"`
			Anchor   string `json:"anchor"`
			Body     string `json:"body"`
			Resolved bool   `json:"resolved"`
		}
		_ = json.Unmarshal(rawArgs, &a)
		sh := h.store.ResolveShare(a.Slug)
		if sh == nil {
			return fail(store.ErrNotFound)
		}
		st, err := h.stateCache.Get(h.store.StateDBPath(sh))
		if err != nil {
			return fail(err)
		}
		switch name {
		case "list_comments":
			list, err := st.ListComments(ctx)
			if err != nil {
				return fail(err)
			}
			return map[string]any{"comments": list}, false
		case "add_comment":
			c, err := st.AddComment(ctx, state.Comment{
				ID:          newID(),
				File:        strings.TrimPrefix(a.File, "/"),
				Anchor:      a.Anchor,
				Body:        a.Body,
				AuthorEmail: actor.Email,
				AuthorName:  actor.Name,
			})
			if err != nil {
				return fail(err)
			}
			return c, false
		default:
			c, err := st.SetCommentResolved(ctx, a.ID, a.Resolved, actor.Email)
			if err != nil {
				return fail(err)
			}
			return c, false
		}

	default:
		return fail(fmt.Errorf("unknown tool %q", name))
	}
}

func apiPath(raw string) string {
	clean := strings.Trim(strings.TrimSpace(raw), "/")
	if clean == "" {
		return "/"
	}
	return "/" + clean
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func objSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func toolDefinitions() []toolDef {
	str := func(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
	boolT := func(desc string) map[string]any { return map[string]any{"type": "boolean", "description": desc} }
	intT := func(desc string) map[string]any { return map[string]any{"type": "integer", "description": desc} }
	paramsT := map[string]any{"type": "array", "description": "Positional SQL bind parameters (?, ?)", "items": map[string]any{}}

	return []toolDef{
		{Name: "ls", Description: "List entries in a directory (admin calls include the hidden .stache metadata directory).", InputSchema: objSchema(map[string]any{"path": str("Directory path, default /")})},
		{Name: "stat", Description: "Inspect metadata (including sha256) for a file or directory.", InputSchema: objSchema(map[string]any{"path": str("Target path")}, "path")},
		{Name: "mkdir", Description: "Create a directory (and any missing parents).", InputSchema: objSchema(map[string]any{"path": str("Directory path")}, "path")},
		{Name: "mv", Description: "Move or rename a file or directory.", InputSchema: objSchema(map[string]any{"from": str("Source path"), "to": str("Destination path")}, "from", "to")},
		{Name: "cp", Description: "Copy a file or directory.", InputSchema: objSchema(map[string]any{"from": str("Source path"), "to": str("Destination path"), "recursive": boolT("Copy directory recursively")}, "from", "to")},
		{Name: "rm", Description: "Remove a file or directory.", InputSchema: objSchema(map[string]any{"path": str("Target path"), "recursive": boolT("Remove non-empty directory")}, "path")},
		{Name: "read_file", Description: "Read a text file with optional 1-based line offset/limit and sha256 (admins can read .stache/share.json).", InputSchema: objSchema(map[string]any{"path": str("File path"), "offset": intT("1-based start line"), "limit": intT("Max lines")}, "path")},
		{Name: "write_file", Description: "Write a text file with optional expected_sha256 or create_only CAS.", InputSchema: objSchema(map[string]any{"path": str("File path"), "content": str("File content"), "expected_sha256": str("Optional expected current sha256 for CAS"), "create_only": boolT("Fail if file already exists")}, "path", "content")},
		{Name: "edit_file", Description: "Replace exact text in a file with optimistic concurrency.", InputSchema: objSchema(map[string]any{"path": str("File path"), "old_text": str("Exact text to find"), "new_text": str("Replacement text"), "replace_all": boolT("Replace all occurrences"), "expected_sha256": str("Optional expected current sha256")}, "path", "old_text", "new_text")},
		{Name: "glob_files", Description: "Find files matching a glob pattern (supports **).", InputSchema: objSchema(map[string]any{"pattern": str("Glob pattern"), "path": str("Base directory"), "limit": intT("Max matches")}, "pattern")},
		{Name: "grep_files", Description: "Search file contents (uses rg if available).", InputSchema: objSchema(map[string]any{"pattern": str("Regex or literal pattern"), "path": str("Base directory"), "include": str("Filename glob filter"), "case_sensitive": boolT("Case sensitive (default true)"), "literal": boolT("Fixed string search"), "limit": intT("Max matches")}, "pattern")},
		{Name: "run_lua", Description: "Run a sandboxed Lua script with transactional fs, json, csv, and sqlite modules. Commits atomically with optimistic concurrency or rolls back on error/conflict.", InputSchema: objSchema(map[string]any{"code": str("Lua source code"), "dry_run": boolT("Run without committing writes"), "timeout_ms": intT("Timeout in ms (default 5000, max 15000)")}, "code")},
		{Name: "sqlite_query", Description: "Run a read-only SQL query against a SQLite file stored in the filesystem (e.g. /crm/contacts.sqlite).", InputSchema: objSchema(map[string]any{"path": str("Path to the SQLite file"), "sql": str("SQL query"), "params": paramsT, "max_rows": intT("Max rows (default 500)")}, "path", "sql")},
		{Name: "sqlite_exec", Description: "Run transactional write SQL against a SQLite file in the filesystem. Supports create and expected_sha256 CAS; returns the new file sha256.", InputSchema: objSchema(map[string]any{"path": str("Path to the SQLite file"), "sql": str("SQL statement(s) to execute"), "params": paramsT, "create": boolT("Create the database file if missing"), "expected_sha256": str("Optional expected current file sha256 for CAS")}, "path", "sql")},
		{Name: "share_directory", Description: "Share a directory as a stache (whole subtree, no nested shares).", InputSchema: objSchema(map[string]any{"path": str("Directory path"), "slug": str("Optional URL slug"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow anonymous public reads"), "entry": str("Entry file path"), "kind": str("auto|app|markdown|static|file|collection")}, "path")},
		{Name: "update_share", Description: "Update an existing share's metadata or access.", InputSchema: objSchema(map[string]any{"slug": str("Share slug or path"), "title": str("Title"), "description": str("Description"), "public": boolT("Allow public reads"), "entry": str("Entry file"), "kind": str("Kind")}, "slug")},
		{Name: "get_share", Description: "Inspect a share by slug or path.", InputSchema: objSchema(map[string]any{"slug": str("Share slug or path")}, "slug")},
		{Name: "list_shares", Description: "List all shared directories.", InputSchema: objSchema(map[string]any{})},
		{Name: "unshare_directory", Description: "Remove a directory's public share binding (files remain).", InputSchema: objSchema(map[string]any{"slug": str("Share slug or path")}, "slug")},
		{Name: "get_state", Description: "Read per-stache JSON state.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "put_state", Description: "Replace per-stache JSON state with optional if_match version.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "value": map[string]any{"description": "JSON value"}, "if_match": intT("Expected version")}, "slug", "value")},
		{Name: "patch_state", Description: "RFC 7396 merge-patch per-stache JSON state.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "patch": map[string]any{"description": "JSON merge patch"}, "if_match": intT("Expected version")}, "slug", "patch")},
		{Name: "reset_state", Description: "Reset per-stache JSON state to null.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "list_comments", Description: "List review comments on a stache.", InputSchema: objSchema(map[string]any{"slug": str("Share slug")}, "slug")},
		{Name: "add_comment", Description: "Add a review comment to a stache.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "file": str("Relative file path"), "anchor": str("Anchor"), "body": str("Comment body")}, "slug", "body")},
		{Name: "resolve_comment", Description: "Resolve or unresolve a comment.", InputSchema: objSchema(map[string]any{"slug": str("Share slug"), "id": str("Comment ID"), "resolved": boolT("Resolved state")}, "slug", "id", "resolved")},
	}
}
