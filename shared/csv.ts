/**
 * Generic RFC 4180 CSV parsing, querying and in-place editing.
 *
 * The first row is always the header. Parsing and serialization preserve the
 * file's delimiter, BOM, line-ending style and trailing newline so a small edit
 * does not churn the rest of the file. Values are treated as strings; callers
 * may pass numbers, booleans or null and they are coerced to their string form
 * (`null` becomes `""`).
 */

export type CsvCellValue = string | number | boolean | null | undefined;

export class CsvParseError extends Error {
  constructor(message: string) {
    super(message);
    this.name = "CsvParseError";
  }
}

export interface CsvDocument {
  /** Includes the header row at index 0. Empty when the file is empty. */
  rows: string[][];
  delimiter: string;
  eol: "\n" | "\r\n";
  bom: boolean;
  trailingNewline: boolean;
}

export interface CsvFilter {
  column: string;
  equals?: string;
  notEquals?: string;
  contains?: string;
  startsWith?: string;
  endsWith?: string;
  empty?: boolean;
  caseSensitive?: boolean;
}

export interface CsvQueryData {
  columns: string[];
  selectedColumns: string[];
  rows: Record<string, string>[];
  rowNumbers: number[];
  totalRows: number;
  matchedRows: number;
  offset: number;
  limit: number;
  hasMore: boolean;
}

export type CsvQueryOutcome =
  | { ok: true; data: CsvQueryData }
  | { ok: false; message: string };

export interface CsvEditCounts {
  addedColumns: number;
  updated: number;
  deleted: number;
  upserted: number;
  inserted: number;
  appended: number;
}

export type CsvEditOutcome =
  | { ok: true; doc: CsvDocument; header: string[]; counts: CsvEditCounts }
  | { ok: false; message: string };

export const MAX_CSV_QUERY_LIMIT = 500;
export const DEFAULT_CSV_QUERY_LIMIT = 50;

function isRecord(value: unknown): value is Record<string, unknown> {
  return Boolean(value) && typeof value === "object" && !Array.isArray(value);
}

export function parseCsv(text: string, delimiter = ","): CsvDocument {
  let input = text;
  const bom = input.charCodeAt(0) === 0xfeff;
  if (bom) input = input.slice(1);
  const eol: "\n" | "\r\n" = input.includes("\r\n") ? "\r\n" : "\n";
  if (input.length === 0) {
    return { rows: [], delimiter, eol, bom, trailingNewline: false };
  }
  const trailingNewline = input.endsWith("\n");
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let inQuotes = false;
  let hasPendingRow = false;
  let index = 0;

  const pushField = () => {
    row.push(field);
    field = "";
  };
  const pushRow = () => {
    pushField();
    rows.push(row);
    row = [];
    hasPendingRow = false;
  };

  while (index < input.length) {
    const ch = input[index]!;
    if (inQuotes) {
      hasPendingRow = true;
      if (ch === '"') {
        if (input[index + 1] === '"') {
          field += '"';
          index += 2;
          continue;
        }
        inQuotes = false;
        index += 1;
        continue;
      }
      field += ch;
      index += 1;
      continue;
    }
    if (ch === '"' && field === "") {
      inQuotes = true;
      hasPendingRow = true;
      index += 1;
      continue;
    }
    if (ch === delimiter) {
      hasPendingRow = true;
      pushField();
      index += 1;
      continue;
    }
    if (ch === "\r" && input[index + 1] === "\n") {
      pushRow();
      index += 2;
      continue;
    }
    if (ch === "\n") {
      pushRow();
      index += 1;
      continue;
    }
    hasPendingRow = true;
    field += ch;
    index += 1;
  }
  if (inQuotes) {
    throw new CsvParseError(`Unclosed quoted field in CSV (row ${rows.length + 1}).`);
  }
  if (hasPendingRow) pushRow();
  return { rows, delimiter, eol, bom, trailingNewline };
}

function encodeCsvField(value: string, delimiter: string): string {
  if (
    value.includes(delimiter) ||
    value.includes('"') ||
    value.includes("\n") ||
    value.includes("\r")
  ) {
    return `"${value.replace(/"/g, '""')}"`;
  }
  return value;
}

export function serializeCsv(doc: CsvDocument): string {
  if (doc.rows.length === 0) return doc.bom ? "\uFEFF" : "";
  const body = doc.rows
    .map((row) => row.map((cell) => encodeCsvField(cell, doc.delimiter)).join(doc.delimiter))
    .join(doc.eol);
  const withEnding = doc.trailingNewline ? body + doc.eol : body;
  return (doc.bom ? "\uFEFF" : "") + withEnding;
}

export function validateCsvHeader(
  doc: CsvDocument,
): { ok: true; header: string[]; indexByColumn: Map<string, number> } | { ok: false; message: string } {
  if (doc.rows.length === 0) {
    return { ok: false, message: "CSV file has no header row." };
  }
  const header = doc.rows[0]!;
  if (header.length === 0) {
    return { ok: false, message: "CSV file has no columns." };
  }
  const indexByColumn = new Map<string, number>();
  for (let index = 0; index < header.length; index += 1) {
    const name = header[index]!;
    if (!name.trim()) {
      return { ok: false, message: `CSV header column ${index + 1} has an empty name.` };
    }
    if (indexByColumn.has(name)) {
      return { ok: false, message: `CSV header has duplicate column “${name}”.` };
    }
    indexByColumn.set(name, index);
  }
  return { ok: true, header, indexByColumn };
}

export function csvCellString(value: unknown): string | null {
  if (value === null || value === undefined) return "";
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") return String(value);
  return null;
}

function parseFilters(
  raw: unknown,
  indexByColumn: Map<string, number>,
): CsvFilter[] | string {
  if (raw === undefined) return [];
  if (!Array.isArray(raw)) return "filters must be an array of filter objects.";
  const filters: CsvFilter[] = [];
  for (let index = 0; index < raw.length; index += 1) {
    const item = raw[index];
    if (!isRecord(item)) return `filters[${index}] must be an object.`;
    if (typeof item.column !== "string" || !indexByColumn.has(item.column)) {
      return `filters[${index}].column must name an existing column.`;
    }
    const filter: CsvFilter = { column: item.column };
    const stringKeys = ["equals", "notEquals", "contains", "startsWith", "endsWith"] as const;
    let hasCondition = false;
    for (const key of stringKeys) {
      if (item[key] !== undefined) {
        if (typeof item[key] !== "string") return `filters[${index}].${key} must be a string.`;
        filter[key] = item[key] as string;
        hasCondition = true;
      }
    }
    if (item.empty !== undefined) {
      if (typeof item.empty !== "boolean") return `filters[${index}].empty must be true or false.`;
      filter.empty = item.empty;
      hasCondition = true;
    }
    if (item.caseSensitive !== undefined) {
      if (typeof item.caseSensitive !== "boolean") {
        return `filters[${index}].caseSensitive must be true or false.`;
      }
      filter.caseSensitive = item.caseSensitive;
    }
    if (!hasCondition) {
      return `filters[${index}] needs at least one of equals, notEquals, contains, startsWith, endsWith or empty.`;
    }
    filters.push(filter);
  }
  return filters;
}

function matchesFilter(cell: string, filter: CsvFilter): boolean {
  const caseSensitive = filter.caseSensitive === true;
  const norm = (value: string) => (caseSensitive ? value : value.toLowerCase());
  const value = norm(cell);
  if (filter.equals !== undefined && value !== norm(filter.equals)) return false;
  if (filter.notEquals !== undefined && value === norm(filter.notEquals)) return false;
  if (filter.contains !== undefined && !value.includes(norm(filter.contains))) return false;
  if (filter.startsWith !== undefined && !value.startsWith(norm(filter.startsWith))) return false;
  if (filter.endsWith !== undefined && !value.endsWith(norm(filter.endsWith))) return false;
  if (filter.empty !== undefined && (cell === "") !== filter.empty) return false;
  return true;
}

export function queryCsv(doc: CsvDocument, rawOptions: unknown = {}): CsvQueryOutcome {
  const validated = validateCsvHeader(doc);
  if (!validated.ok) return { ok: false, message: validated.message };
  const { header, indexByColumn } = validated;
  const options = isRecord(rawOptions) ? rawOptions : {};

  let offset = 0;
  if (options.offset !== undefined) {
    if (typeof options.offset !== "number" || !Number.isFinite(options.offset) || options.offset < 0) {
      return { ok: false, message: "offset must be a non-negative integer." };
    }
    offset = Math.floor(options.offset);
  }
  let limit = DEFAULT_CSV_QUERY_LIMIT;
  if (options.limit !== undefined) {
    if (typeof options.limit !== "number" || !Number.isFinite(options.limit) || options.limit < 1) {
      return { ok: false, message: "limit must be a positive integer." };
    }
    limit = Math.min(Math.max(Math.floor(options.limit), 1), MAX_CSV_QUERY_LIMIT);
  }

  let selectedColumns = header;
  if (options.columns !== undefined) {
    if (
      !Array.isArray(options.columns) ||
      !options.columns.every((column): column is string => typeof column === "string")
    ) {
      return { ok: false, message: "columns must be an array of column names." };
    }
    for (const column of options.columns) {
      if (!indexByColumn.has(column)) {
        return { ok: false, message: `Unknown column “${column}”.` };
      }
    }
    selectedColumns = options.columns;
  }

  const parsedFilters = parseFilters(options.filters, indexByColumn);
  if (typeof parsedFilters === "string") return { ok: false, message: parsedFilters };

  const dataRows = doc.rows.slice(1);
  const matched: { row: string[]; rowNumber: number }[] = [];
  for (let index = 0; index < dataRows.length; index += 1) {
    const row = dataRows[index]!;
    let keep = true;
    for (const filter of parsedFilters) {
      const columnIndex = indexByColumn.get(filter.column)!;
      if (!matchesFilter(row[columnIndex] ?? "", filter)) {
        keep = false;
        break;
      }
    }
    if (keep) matched.push({ row, rowNumber: index + 1 });
  }

  const page = matched.slice(offset, offset + limit);
  const selectedIndexes = selectedColumns.map((column) => indexByColumn.get(column)!);
  return {
    ok: true,
    data: {
      columns: header,
      selectedColumns,
      rows: page.map(({ row }) => {
        const record: Record<string, string> = {};
        selectedColumns.forEach((column, position) => {
          record[column] = row[selectedIndexes[position]!] ?? "";
        });
        return record;
      }),
      rowNumbers: page.map(({ rowNumber }) => rowNumber),
      totalRows: dataRows.length,
      matchedRows: matched.length,
      offset,
      limit,
      hasMore: offset + page.length < matched.length,
    },
  };
}

export function editCsv(doc: CsvDocument, rawOptions: unknown = {}): CsvEditOutcome {
  const validated = validateCsvHeader(doc);
  if (!validated.ok) return { ok: false, message: validated.message };
  const options = isRecord(rawOptions) ? rawOptions : {};
  const {
    addColumns: addColumnsRaw,
    updates: updatesRaw,
    deleteRows: deleteRowsRaw,
    upsert: upsertRaw,
    append: appendRaw,
  } = options;
  if (
    addColumnsRaw === undefined &&
    updatesRaw === undefined &&
    deleteRowsRaw === undefined &&
    upsertRaw === undefined &&
    appendRaw === undefined
  ) {
    return {
      ok: false,
      message: "Provide at least one of addColumns, updates, deleteRows, upsert or append.",
    };
  }

  const columns = [...validated.header];
  let indexByColumn = new Map(validated.indexByColumn);
  const counts: CsvEditCounts = {
    addedColumns: 0,
    updated: 0,
    deleted: 0,
    upserted: 0,
    inserted: 0,
    appended: 0,
  };

  // Normalize data rows to the header width; refuse non-empty overflow cells.
  let dataRows: string[][] = [];
  const originalData = doc.rows.slice(1);
  for (let rowIndex = 0; rowIndex < originalData.length; rowIndex += 1) {
    const source = originalData[rowIndex]!;
    if (source.length > columns.length) {
      for (let cellIndex = columns.length; cellIndex < source.length; cellIndex += 1) {
        if ((source[cellIndex] ?? "") !== "") {
          return { ok: false, message: `Row ${rowIndex + 1} has more cells than the header.` };
        }
      }
    }
    const row = source.slice(0, columns.length);
    while (row.length < columns.length) row.push("");
    dataRows.push(row);
  }

  if (addColumnsRaw !== undefined) {
    if (!Array.isArray(addColumnsRaw)) return { ok: false, message: "addColumns must be an array." };
    for (let index = 0; index < addColumnsRaw.length; index += 1) {
      const item = addColumnsRaw[index];
      if (!isRecord(item)) return { ok: false, message: `addColumns[${index}] must be an object.` };
      if (typeof item.name !== "string" || !item.name.trim()) {
        return { ok: false, message: `addColumns[${index}].name must be a non-empty string.` };
      }
      if (columns.includes(item.name)) {
        return { ok: false, message: `Column “${item.name}” already exists.` };
      }
      let defaultValue = "";
      if (item.defaultValue !== undefined) {
        const coerced = csvCellString(item.defaultValue);
        if (coerced === null) {
          return { ok: false, message: `addColumns[${index}].defaultValue must be a scalar value.` };
        }
        defaultValue = coerced;
      }
      columns.push(item.name);
      for (const row of dataRows) row.push(defaultValue);
      counts.addedColumns += 1;
    }
    indexByColumn = new Map(columns.map((name, index) => [name, index]));
  }

  if (updatesRaw !== undefined) {
    if (!Array.isArray(updatesRaw)) return { ok: false, message: "updates must be an array." };
    for (let index = 0; index < updatesRaw.length; index += 1) {
      const item = updatesRaw[index];
      if (!isRecord(item)) return { ok: false, message: `updates[${index}] must be an object.` };
      if (
        typeof item.row !== "number" ||
        !Number.isInteger(item.row) ||
        item.row < 1 ||
        item.row > dataRows.length
      ) {
        return {
          ok: false,
          message: `updates[${index}].row must be a data row number between 1 and ${dataRows.length}.`,
        };
      }
      if (!isRecord(item.values) || Object.keys(item.values).length === 0) {
        return { ok: false, message: `updates[${index}].values must be a non-empty object.` };
      }
      for (const [column, rawValue] of Object.entries(item.values)) {
        const columnIndex = indexByColumn.get(column);
        if (columnIndex === undefined) {
          return { ok: false, message: `Unknown column “${column}” in updates[${index}].` };
        }
        const cell = csvCellString(rawValue);
        if (cell === null) {
          return {
            ok: false,
            message: `Value for “${column}” in updates[${index}] must be a string, number, boolean or null.`,
          };
        }
        dataRows[item.row - 1]![columnIndex] = cell;
      }
      counts.updated += 1;
    }
  }

  if (deleteRowsRaw !== undefined) {
    if (!Array.isArray(deleteRowsRaw)) {
      return { ok: false, message: "deleteRows must be an array of data row numbers." };
    }
    const toDelete = new Set<number>();
    for (const rowNumber of deleteRowsRaw) {
      if (
        typeof rowNumber !== "number" ||
        !Number.isInteger(rowNumber) ||
        rowNumber < 1 ||
        rowNumber > dataRows.length
      ) {
        return {
          ok: false,
          message: `deleteRows entries must be data row numbers between 1 and ${dataRows.length}.`,
        };
      }
      toDelete.add(rowNumber);
    }
    if (toDelete.size > 0) {
      dataRows = dataRows.filter((_, index) => !toDelete.has(index + 1));
      counts.deleted += toDelete.size;
    }
  }

  if (upsertRaw !== undefined) {
    if (!isRecord(upsertRaw)) return { ok: false, message: "upsert must be an object with key and rows." };
    const keyRaw = upsertRaw.key;
    const keys: string[] =
      typeof keyRaw === "string"
        ? [keyRaw]
        : Array.isArray(keyRaw) && keyRaw.every((key): key is string => typeof key === "string")
          ? keyRaw
          : [];
    if (keys.length === 0) {
      return { ok: false, message: "upsert.key must be a column name or a non-empty array of column names." };
    }
    for (const key of keys) {
      if (!indexByColumn.has(key)) return { ok: false, message: `Unknown key column “${key}”.` };
    }
    if (!Array.isArray(upsertRaw.rows) || upsertRaw.rows.length === 0) {
      return { ok: false, message: "upsert.rows must be a non-empty array of row objects." };
    }
    for (let index = 0; index < upsertRaw.rows.length; index += 1) {
      const rawRow = upsertRaw.rows[index];
      if (!isRecord(rawRow)) return { ok: false, message: `upsert.rows[${index}] must be an object.` };
      const values: [number, string][] = [];
      const provided = new Set<string>();
      for (const [column, rawValue] of Object.entries(rawRow)) {
        const columnIndex = indexByColumn.get(column);
        if (columnIndex === undefined) {
          return { ok: false, message: `Unknown column “${column}” in upsert.rows[${index}].` };
        }
        const cell = csvCellString(rawValue);
        if (cell === null) {
          return {
            ok: false,
            message: `Value for “${column}” in upsert.rows[${index}] must be a scalar value.`,
          };
        }
        values.push([columnIndex, cell]);
        provided.add(column);
      }
      for (const key of keys) {
        if (!provided.has(key)) {
          return { ok: false, message: `upsert.rows[${index}] is missing key column “${key}”.` };
        }
      }
      const keyIndexes = keys.map((key) => indexByColumn.get(key)!);
      const keyValues = keyIndexes.map((columnIndex) => {
        const found = values.find(([valueIndex]) => valueIndex === columnIndex);
        return found ? found[1] : "";
      });
      if (keyValues.some((value) => value === "")) {
        return { ok: false, message: `upsert.rows[${index}] has an empty key value.` };
      }
      const matches: number[] = [];
      for (let rowIndex = 0; rowIndex < dataRows.length; rowIndex += 1) {
        const row = dataRows[rowIndex]!;
        if (keyIndexes.every((columnIndex, keyIndex) => row[columnIndex] === keyValues[keyIndex])) {
          matches.push(rowIndex);
        }
      }
      if (matches.length > 0) {
        for (const rowIndex of matches) {
          for (const [columnIndex, cell] of values) dataRows[rowIndex]![columnIndex] = cell;
        }
        counts.upserted += 1;
      } else {
        const newRow = new Array<string>(columns.length).fill("");
        for (const [columnIndex, cell] of values) newRow[columnIndex] = cell;
        dataRows.push(newRow);
        counts.inserted += 1;
      }
    }
  }

  if (appendRaw !== undefined) {
    if (!Array.isArray(appendRaw)) return { ok: false, message: "append must be an array of rows." };
    for (let index = 0; index < appendRaw.length; index += 1) {
      const rawRow = appendRaw[index];
      if (Array.isArray(rawRow)) {
        for (let cellIndex = columns.length; cellIndex < rawRow.length; cellIndex += 1) {
          if (rawRow[cellIndex] !== undefined && rawRow[cellIndex] !== null && rawRow[cellIndex] !== "") {
            return { ok: false, message: `append[${index}] has more cells than the header.` };
          }
        }
        const newRow = new Array<string>(columns.length).fill("");
        for (let cellIndex = 0; cellIndex < Math.min(rawRow.length, columns.length); cellIndex += 1) {
          const cell = csvCellString(rawRow[cellIndex]);
          if (cell === null) {
            return { ok: false, message: `append[${index}][${cellIndex}] must be a scalar value.` };
          }
          newRow[cellIndex] = cell;
        }
        dataRows.push(newRow);
      } else if (isRecord(rawRow)) {
        const newRow = new Array<string>(columns.length).fill("");
        for (const [column, rawValue] of Object.entries(rawRow)) {
          const columnIndex = indexByColumn.get(column);
          if (columnIndex === undefined) {
            return { ok: false, message: `Unknown column “${column}” in append[${index}].` };
          }
          const cell = csvCellString(rawValue);
          if (cell === null) {
            return {
              ok: false,
              message: `Value for “${column}” in append[${index}] must be a scalar value.`,
            };
          }
          newRow[columnIndex] = cell;
        }
        dataRows.push(newRow);
      } else {
        return { ok: false, message: `append[${index}] must be an object or an array of cell values.` };
      }
      counts.appended += 1;
    }
  }

  return {
    ok: true,
    doc: { ...doc, rows: [columns, ...dataRows] },
    header: columns,
    counts,
  };
}
