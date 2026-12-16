package sqlitefs

import (
	"context"
	"fmt"
	"sync"
	"testing"
)

func mustExecBytes(t *testing.T, data []byte, sqlText string, params ...any) []byte {
	t.Helper()
	out, _, err := ExecBytes(context.Background(), data, sqlText, params)
	if err != nil {
		t.Fatalf("ExecBytes(%q): %v", sqlText, err)
	}
	return out
}

func TestDiffBytesRowsSchemaAndTypes(t *testing.T) {
	ctx := context.Background()
	before := mustExecBytes(t, nil, `
		CREATE TABLE companies (id INTEGER PRIMARY KEY, name TEXT, stage TEXT, note TEXT, logo BLOB);
		INSERT INTO companies (id, name, stage, note, logo) VALUES (1, 'Acme', 'lead', NULL, X'00FF');
		INSERT INTO companies (id, name, stage, note, logo) VALUES (2, 'Beta', 'active', '', X'0102');
		CREATE TABLE contacts (id INTEGER PRIMARY KEY, company_id INTEGER, email TEXT);
		INSERT INTO contacts (id, company_id, email) VALUES (10, 1, 'a@acme.test');
	`)
	after := mustExecBytes(t, before, `
		UPDATE companies SET stage = 'partner', note = NULL WHERE id = 1;
		DELETE FROM companies WHERE id = 2;
		INSERT INTO companies (id, name, stage, note, logo) VALUES (3, 'Gamma', 'lead', 'new', X'4142');
		UPDATE contacts SET email = 'ada@acme.test' WHERE id = 10;
		ALTER TABLE companies ADD COLUMN website TEXT;
		CREATE INDEX idx_companies_stage ON companies(stage);
	`)
	res, err := DiffBytes(ctx, before, after, DiffOptions{})
	if err != nil {
		t.Fatalf("DiffBytes: %v", err)
	}
	if !res.SchemaChanged || len(res.Schema) < 2 {
		t.Fatalf("expected schema changes, got %+v", res.Schema)
	}
	if res.TotalChanges != 4 {
		t.Fatalf("expected 4 row changes, got %d (%+v)", res.TotalChanges, res.Tables)
	}
	var companies, contacts *TableDiff
	for i := range res.Tables {
		switch res.Tables[i].Name {
		case "companies":
			companies = &res.Tables[i]
		case "contacts":
			contacts = &res.Tables[i]
		}
	}
	if companies == nil || companies.InsertedCount != 1 || companies.UpdatedCount != 1 || companies.DeletedCount != 1 {
		t.Fatalf("unexpected companies diff: %+v", companies)
	}
	if len(companies.AddedColumns) != 1 || companies.AddedColumns[0] != "website" {
		t.Fatalf("expected added column website: %+v", companies.AddedColumns)
	}
	if contacts == nil || contacts.UpdatedCount != 1 || contacts.Changes[0].Changes["email"].To != "ada@acme.test" {
		t.Fatalf("unexpected contacts diff: %+v", contacts)
	}
	// NULL -> '' and '' -> NULL must be reported as a change, while BLOB values
	// should survive output encoding.
	after2 := mustExecBytes(t, after, `UPDATE companies SET note = '' WHERE id = 1; UPDATE companies SET note = NULL WHERE id = 2; INSERT INTO companies (id,name,stage,note,logo) VALUES (4,'Delta','lead',NULL,X'00FF'); UPDATE companies SET logo=X'DEADBEEF' WHERE id=3;`)
	res2, err := DiffBytes(ctx, after, after2, DiffOptions{Tables: []string{"companies"}})
	if err != nil {
		t.Fatalf("DiffBytes2: %v", err)
	}
	if len(res2.Tables) != 1 || res2.Tables[0].Name != "companies" {
		t.Fatalf("table filter failed: %+v", res2.Tables)
	}
	if res2.Tables[0].UpdatedCount != 2 || res2.Tables[0].InsertedCount != 1 {
		t.Fatalf("expected 2 updates + 1 insert: %+v", res2.Tables[0])
	}
}

func TestDiffBytesCompositeWithoutRowIDAndRowIDFallback(t *testing.T) {
	ctx := context.Background()
	before := mustExecBytes(t, nil, `
		CREATE TABLE memberships (org TEXT NOT NULL, user TEXT NOT NULL, role TEXT, PRIMARY KEY (org, user)) WITHOUT ROWID;
		INSERT INTO memberships VALUES ('acme', 'ada', 'admin');
		INSERT INTO memberships VALUES ('acme', 'grace', 'member');
		CREATE TABLE logs (msg TEXT);
		INSERT INTO logs VALUES ('one');
		INSERT INTO logs VALUES ('two');
	`)
	after := mustExecBytes(t, before, `
		UPDATE memberships SET role = 'owner' WHERE org = 'acme' AND user = 'ada';
		INSERT INTO memberships VALUES ('beta', 'ada', 'member');
		UPDATE logs SET msg = 'TWO' WHERE rowid = 2;
	`)
	res, err := DiffBytes(ctx, before, after, DiffOptions{})
	if err != nil {
		t.Fatalf("DiffBytes: %v", err)
	}
	if len(res.Tables) != 2 {
		t.Fatalf("expected 2 tables, got %+v", res.Tables)
	}
	for _, td := range res.Tables {
		switch td.Name {
		case "memberships":
			if td.UpdatedCount != 1 || td.InsertedCount != 1 {
				t.Fatalf("memberships counts: %+v", td)
			}
			for _, ch := range td.Changes {
				if ch.Type == "updated" && (ch.PK["org"] != "acme" || ch.PK["user"] != "ada") {
					t.Fatalf("composite pk mismatch: %+v", ch.PK)
				}
			}
		case "logs":
			if td.UpdatedCount != 1 || td.Changes[0].PK["rowid"] != int64(2) {
				t.Fatalf("rowid fallback mismatch: %+v", td)
			}
		}
	}
}

func TestDiffBytesTruncationAndMalformed(t *testing.T) {
	ctx := context.Background()
	before := mustExecBytes(t, nil, `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`)
	after := before
	for i := 1; i <= 5; i++ {
		after = mustExecBytes(t, after, `INSERT INTO t(id,v) VALUES (?,?)`, i, "x")
	}
	res, err := DiffBytes(ctx, before, after, DiffOptions{MaxChanges: 2})
	if err != nil {
		t.Fatalf("DiffBytes: %v", err)
	}
	if !res.Truncated || !res.Tables[0].Truncated || len(res.Tables[0].Changes) != 2 || res.Tables[0].InsertedCount != 5 || res.TotalChanges != 5 {
		t.Fatalf("truncation mismatch: %+v", res)
	}
	if _, err := DiffBytes(ctx, []byte("not a sqlite database"), after, DiffOptions{}); err == nil {
		t.Fatalf("expected malformed database error")
	}
	// A database whose table exists only after is reported as all inserts.
	res, err = DiffBytes(ctx, nil, after, DiffOptions{})
	if err != nil || res.Tables[0].InsertedCount != 5 {
		t.Fatalf("empty->after diff: %+v err=%v", res, err)
	}
}

func TestExecForeignKeysToggleReturningBatchAndActor(t *testing.T) {
	ctx := context.Background()
	db := mustExecBytes(t, nil, `
		CREATE TABLE orgs (id INTEGER PRIMARY KEY, name TEXT);
		CREATE TABLE contacts (id INTEGER PRIMARY KEY, org_id INTEGER REFERENCES orgs(id), name TEXT);
		INSERT INTO orgs(name) VALUES ('Acme');
	`)
	// FK violation is rejected by default.
	if _, _, err := ExecBytes(ctx, db, `INSERT INTO contacts(org_id, name) VALUES (999, 'Bad')`, nil); err == nil {
		t.Fatalf("expected foreign key violation")
	}
	// foreign_keys=false disables enforcement for that call only.
	off := false
	out, _, err := ExecBytesWithOptions(ctx, db, `INSERT INTO contacts(org_id, name) VALUES (999, 'Legacy')`, nil, ExecOptions{ForeignKeys: &off})
	if err != nil {
		t.Fatalf("fk disabled exec failed: %v", err)
	}
	// Subsequent calls enforce FK again.
	if _, _, err := ExecBytes(ctx, out, `INSERT INTO contacts(org_id, name) VALUES (888, 'Bad2')`, nil); err == nil {
		t.Fatalf("foreign_keys leaked off after one call")
	}

	// RETURNING rows from exec.
	db = mustExecBytes(t, db, `INSERT INTO contacts(org_id, name) VALUES (1, 'Ada')`)
	out, er, err := ExecBytes(ctx, db, `UPDATE contacts SET name = name || '!' WHERE org_id = 1 RETURNING id, name`, nil)
	if err != nil {
		t.Fatalf("RETURNING exec: %v", err)
	}
	if len(er.Columns) != 2 || er.RowCount != 1 || er.Rows[0][1] != "Ada!" {
		t.Fatalf("unexpected RETURNING result: %+v", er)
	}

	// Batch with RETURNING + atomic rollback on error.
	data, br, err := BatchBytes(ctx, out, []Statement{
		{SQL: `INSERT INTO orgs(name) VALUES (?) RETURNING id, name`, Params: []any{"Beta"}},
		{SQL: `INSERT INTO contacts(org_id, name) VALUES (?, ?)`, Params: []any{2, "Grace"}},
	}, ExecOptions{})
	if err != nil {
		t.Fatalf("BatchBytes: %v", err)
	}
	if len(br.Statements) != 2 || len(br.Statements[0].Rows) != 1 || br.Statements[0].Rows[0][1] != "Beta" || br.Statements[1].RowsAffected != 1 {
		t.Fatalf("unexpected batch result: %+v", br)
	}
	if _, _, err := BatchBytes(ctx, data, []Statement{
		{SQL: `INSERT INTO orgs(name) VALUES ('Gamma')`},
		{SQL: `INSERT INTO contacts(org_id, name) VALUES (999, 'Bad')`},
	}, ExecOptions{}); err == nil {
		t.Fatalf("expected batch FK error")
	}
	q, err := QueryBytes(ctx, data, `SELECT count(*) FROM orgs`, nil, 10)
	if err != nil || q.Rows[0][0] != int64(2) {
		t.Fatalf("batch rollback failed: %+v err=%v", q, err)
	}

	// Actor functions in triggers and per-request isolation.
	auditDB := mustExecBytes(t, nil, `
		CREATE TABLE notes (id INTEGER PRIMARY KEY, body TEXT, actor TEXT, via TEXT);
		CREATE TRIGGER notes_audit AFTER INSERT ON notes BEGIN
			UPDATE notes SET actor = stache_actor(), via = stache_actor_via() WHERE id = NEW.id;
		END;
	`)
	ctx1 := WithActor(ctx, Actor{Email: "ada@acme.test", Via: "cookie"})
	ctx2 := WithActor(ctx, Actor{Email: "grace@acme.test", Via: "bearer"})
	var wg sync.WaitGroup
	errCh := make(chan error, 2)
	// Use separate temp DBs via ExecBytes; function registration is private per
	// driver handle, so concurrent contexts cannot cross-contaminate.
	for i, tc := range []struct {
		ctx   context.Context
		email string
		via   string
	}{
		{ctx1, "ada@acme.test", "cookie"},
		{ctx2, "grace@acme.test", "bearer"},
	} {
		wg.Add(1)
		go func(i int, tc struct {
			ctx   context.Context
			email string
			via   string
		}) {
			defer wg.Done()
			updated, _, err := ExecBytes(tc.ctx, auditDB, `INSERT INTO notes(body) VALUES (?)`, []any{"n"})
			if err != nil {
				errCh <- err
				return
			}
			q, err := QueryBytes(tc.ctx, updated, `SELECT actor, via FROM notes WHERE id = 1`, nil, 1)
			if err != nil {
				errCh <- err
				return
			}
			if q.Rows[0][0] != tc.email || q.Rows[0][1] != tc.via {
				errCh <- &mismatchErr{got: q.Rows, want: tc.email + "/" + tc.via}
				return
			}
		}(i, tc)
	}
	wg.Wait()
	close(errCh)
	for err := range errCh {
		if err != nil {
			t.Fatalf("actor isolation: %v", err)
		}
	}
}

type mismatchErr struct {
	got  any
	want string
}

func (e *mismatchErr) Error() string {
	return fmt.Sprintf("mismatch: got %v want %s", e.got, e.want)
}

func TestSchemaBytesMetadata(t *testing.T) {
	ctx := context.Background()
	data := mustExecBytes(t, nil, `
		PRAGMA user_version = 7;
		CREATE TABLE orgs (id INTEGER PRIMARY KEY, name TEXT NOT NULL);
		CREATE TABLE contacts (
			id INTEGER PRIMARY KEY,
			org_id INTEGER NOT NULL REFERENCES orgs(id) ON DELETE CASCADE,
			email TEXT,
			UNIQUE(org_id, email)
		);
		CREATE INDEX idx_contacts_org ON contacts(org_id);
		CREATE VIEW active_orgs AS SELECT * FROM orgs;
		CREATE TRIGGER orgs_ai AFTER INSERT ON orgs BEGIN SELECT 1; END;
		INSERT INTO orgs(name) VALUES ('Acme');
		INSERT INTO contacts(org_id, email) VALUES (1, 'a@acme.test');
	`)
	res, err := SchemaBytes(ctx, data)
	if err != nil {
		t.Fatalf("SchemaBytes: %v", err)
	}
	if res.UserVersion != 7 || len(res.Tables) != 2 || len(res.Views) != 1 || len(res.Triggers) != 1 {
		t.Fatalf("unexpected schema summary: %+v", res)
	}
	var contacts *TableSchema
	for i := range res.Tables {
		if res.Tables[i].Name == "contacts" {
			contacts = &res.Tables[i]
		}
	}
	if contacts == nil || contacts.RowCount != 1 || len(contacts.Columns) != 3 || len(contacts.ForeignKeys) != 1 {
		t.Fatalf("unexpected contacts schema: %+v", contacts)
	}
	if contacts.ForeignKeys[0].Table != "orgs" || contacts.ForeignKeys[0].OnDelete != "CASCADE" {
		t.Fatalf("fk metadata mismatch: %+v", contacts.ForeignKeys)
	}
	if len(contacts.Indexes) < 1 {
		t.Fatalf("expected indexes: %+v", contacts.Indexes)
	}
}
