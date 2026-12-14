import { describe, expect, it } from "vitest";
import { CsvParseError, editCsv, parseCsv, queryCsv, serializeCsv, validateCsvHeader } from "../shared/csv";

describe("CSV parse and serialize", () => {
  it("round-trips RFC 4180 quoting, embedded newlines and CRLF", () => {
    const source = 'name,note,count\r\nAlice,"hello, ""world""",3\r\nBob,"line one\nline two",4\r\n';
    const doc = parseCsv(source);
    expect(doc.delimiter).toBe(",");
    expect(doc.eol).toBe("\r\n");
    expect(doc.trailingNewline).toBe(true);
    expect(doc.rows).toEqual([
      ["name", "note", "count"],
      ["Alice", 'hello, "world"', "3"],
      ["Bob", "line one\nline two", "4"],
    ]);
    expect(serializeCsv(doc)).toBe(source);
  });

  it("preserves BOM, tabs, and missing trailing newline", () => {
    const source = '\uFEFFid\tvalue\n1\ta';
    const doc = parseCsv(source, "\t");
    expect(doc.bom).toBe(true);
    expect(doc.trailingNewline).toBe(false);
    expect(doc.rows).toEqual([
      ["id", "value"],
      ["1", "a"],
    ]);
    expect(serializeCsv(doc)).toBe(source);
  });

  it("parses empty quoted fields and empty files", () => {
    expect(parseCsv("").rows).toEqual([]);
    expect(parseCsv('""').rows).toEqual([[""]]);
    expect(parseCsv("a,b\n").rows).toEqual([["a", "b"]]);
    expect(parseCsv("a,\n").rows).toEqual([["a", ""]]);
  });

  it("rejects unclosed quoted fields", () => {
    expect(() => parseCsv('a,b\n1,"unclosed\n')).toThrow(CsvParseError);
    expect(() => parseCsv('a,b\n"open,quote\n')).toThrow(CsvParseError);
  });

  it("quotes only fields that need it and validates headers", () => {
    const doc = parseCsv("a,b\n");
    expect(serializeCsv({ ...doc, rows: [["a", "b"], ["x,y", 'q"z']] })).toBe(
      'a,b\n"x,y","q""z"\n',
    );
    expect(validateCsvHeader(parseCsv("")).ok).toBe(false);
    expect(validateCsvHeader(parseCsv("a,a\n1,2\n")).ok).toBe(false);
    expect(validateCsvHeader(parseCsv("a,\n1,2\n")).ok).toBe(false);
    expect(validateCsvHeader(parseCsv("a,b\n1,2\n")).ok).toBe(true);
  });
});

describe("queryCsv", () => {
  const doc = parseCsv(
    "name,status,score\nAlice,done,10\nBob,open,20\nCarol,done,30\nDave,blocked,40\n",
  );

  it("returns header, row objects and 1-based data row numbers", () => {
    const result = queryCsv(doc, { limit: 2 });
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.data.columns).toEqual(["name", "status", "score"]);
    expect(result.data.selectedColumns).toEqual(["name", "status", "score"]);
    expect(result.data.rows).toEqual([
      { name: "Alice", status: "done", score: "10" },
      { name: "Bob", status: "open", score: "20" },
    ]);
    expect(result.data.rowNumbers).toEqual([1, 2]);
    expect(result.data.totalRows).toBe(4);
    expect(result.data.matchedRows).toBe(4);
    expect(result.data.hasMore).toBe(true);
  });

  it("supports offset, projection and AND filters", () => {
    const result = queryCsv(doc, {
      offset: 1,
      limit: 10,
      columns: ["name", "status"],
      filters: [{ column: "status", equals: "DONE" }],
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.data.selectedColumns).toEqual(["name", "status"]);
    expect(result.data.rows).toEqual([{ name: "Carol", status: "done" }]);
    expect(result.data.rowNumbers).toEqual([3]);
    expect(result.data.matchedRows).toBe(2);
    expect(result.data.hasMore).toBe(false);

    const contains = queryCsv(doc, { filters: [{ column: "name", contains: "a" }] });
    expect(contains.ok && contains.data.rows.map((row) => row.name)).toEqual([
      "Alice",
      "Carol",
      "Dave",
    ]);
    const sensitive = queryCsv(doc, {
      filters: [{ column: "status", equals: "DONE", caseSensitive: true }],
    });
    expect(sensitive.ok && sensitive.data.matchedRows).toBe(0);
  });

  it("reports invalid options", () => {
    expect(queryCsv(doc, { columns: ["missing"] }).ok).toBe(false);
    expect(queryCsv(doc, { filters: [{ column: "missing", equals: "x" }] }).ok).toBe(false);
    expect(queryCsv(doc, { filters: [{ column: "name" }] }).ok).toBe(false);
    expect(queryCsv(doc, { offset: -1 }).ok).toBe(false);
    expect(queryCsv(doc, { limit: 0 }).ok).toBe(false);
  });
});

describe("editCsv", () => {
  it("adds columns, updates, deletes, upserts and appends in one call", () => {
    const doc = parseCsv("id,status,owner\n1,open,Alice\n2,done,Bob\n3,open,Carol\n");
    const result = editCsv(doc, {
      addColumns: [{ name: "priority", defaultValue: "low" }],
      updates: [{ row: 2, values: { status: "open", priority: "high" } }],
      deleteRows: [3],
      upsert: {
        key: "id",
        rows: [
          { id: "1", status: "done", owner: "Alice", priority: "low" },
          { id: "4", status: "open", owner: "Dave", priority: "high" },
        ],
      },
      append: [{ id: 5, status: "new", owner: "Eve" }, ["6", "new", "Frank", "low"]],
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.header).toEqual(["id", "status", "owner", "priority"]);
    expect(result.counts).toEqual({
      addedColumns: 1,
      updated: 1,
      deleted: 1,
      upserted: 1,
      inserted: 1,
      appended: 2,
    });
    expect(serializeCsv(result.doc)).toBe(
      "id,status,owner,priority\n" +
        "1,done,Alice,low\n" +
        "2,open,Bob,high\n" +
        "4,open,Dave,high\n" +
        "5,new,Eve,\n" +
        "6,new,Frank,low\n",
    );
  });

  it("supports composite upsert keys and updates every matching row", () => {
    const doc = parseCsv("team,name,score\na,Alice,1\na,Alice,2\nb,Bob,3\n");
    const result = editCsv(doc, {
      upsert: { key: ["team", "name"], rows: [{ team: "a", name: "Alice", score: 9 }] },
    });
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(result.counts.upserted).toBe(1);
    expect(result.doc.rows).toEqual([
      ["team", "name", "score"],
      ["a", "Alice", "9"],
      ["a", "Alice", "9"],
      ["b", "Bob", "3"],
    ]);
  });

  it("preserves delimiter, BOM, line endings and trailing newline", () => {
    const source = '\uFEFFid\tname\r\n1\tAlice\r\n';
    const doc = parseCsv(source, "\t");
    const result = editCsv(doc, { updates: [{ row: 1, values: { name: "Alicia" } }] });
    expect(result.ok).toBe(true);
    if (!result.ok) return;
    expect(serializeCsv(result.doc)).toBe('\uFEFFid\tname\r\n1\tAlicia\r\n');
  });

  it("rejects invalid operations without changing the document", () => {
    const doc = parseCsv("id,name\n1,Alice\n");
    expect(editCsv(doc, {}).ok).toBe(false);
    expect(editCsv(doc, { addColumns: [{ name: "id" }] }).ok).toBe(false);
    expect(editCsv(doc, { updates: [{ row: 9, values: { name: "x" } }] }).ok).toBe(false);
    expect(editCsv(doc, { updates: [{ row: 1, values: { missing: "x" } }] }).ok).toBe(false);
    expect(editCsv(doc, { deleteRows: [0] }).ok).toBe(false);
    expect(editCsv(doc, { upsert: { key: "id", rows: [{ name: "Bob" }] } }).ok).toBe(false);
    expect(editCsv(doc, { upsert: { key: "id", rows: [{ id: "", name: "Bob" }] } }).ok).toBe(false);
    expect(editCsv(doc, { append: [{ missing: "x" }] }).ok).toBe(false);
    expect(editCsv(parseCsv("id,name\n1,Alice,extra\n"), { updates: [] }).ok).toBe(false);
    expect(editCsv(parseCsv(""), { append: [["a"]] }).ok).toBe(false);
  });
});
