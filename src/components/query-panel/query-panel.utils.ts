import type { MongoDocument } from 'api/explorer.types';
import type { WorkbenchQueryMode } from 'api/explorer.types';
import { exactIntegers } from '../query-editor/query-editor.utils';

const MAX_COLUMNS = 20;

export function formatCellValue(value: unknown): string {
  if (value === null || value === undefined) return '—';
  if (typeof value === 'object') return JSON.stringify(value);
  return String(value);
}

export function formatDetailValue(value: unknown): string {
  return typeof value === 'object' && value !== null ? JSON.stringify(value, null, 2) : formatCellValue(value);
}

// Documents are schemaless, so columns are the distinct keys across all results.
export function allColumns(documents: MongoDocument[]): string[] {
  return Array.from(new Set(documents.flatMap((doc) => Object.keys(doc))));
}

// The table shows only the first ones; exports use allColumns.
export function resultColumns(documents: MongoDocument[]): string[] {
  return allColumns(documents).slice(0, MAX_COLUMNS);
}

function csvValue(value: unknown): string {
  let formatted =
    typeof value === 'object' && value !== null ? JSON.stringify(value) : value == null ? '' : String(value);
  if (typeof value !== 'number' && /^[=+\-@]/.test(formatted)) {
    formatted = `'${formatted}`;
  }
  return `"${formatted.replaceAll('"', '""')}"`;
}

export function serializeResultsCsv(documents: MongoDocument[], columns: string[]): string {
  const rows = [columns.map(csvValue).join(',')];
  for (const document of documents) {
    rows.push(columns.map((column) => csvValue(document[column])).join(','));
  }
  return rows.join('\n');
}

export function serializeResultsJsonLines(documents: MongoDocument[]): string {
  return documents.map((document) => JSON.stringify(document)).join('\n');
}

export function mongoshSnippet(
  db: string,
  collection: string,
  mode: WorkbenchQueryMode,
  source: string
): string {
  const database = JSON.stringify(db);
  const targetCollection = JSON.stringify(collection);
  const ejson = JSON.stringify(exactIntegers(source));
  if (mode === 'find') {
    return `(() => {\n  const query = EJSON.parse(${ejson});\n  return db.getSiblingDB(${database}).getCollection(${targetCollection})\n    .find(query.filter ?? {}, query.projection)\n    .sort(query.sort ?? {})\n    .limit(query.limit ?? 20);\n})()`;
  }
  if (mode === 'mql') {
    // The database is chosen in the tree and the collection may be too, so name both.
    const command = source.trim().replace(/;\s*$/, '');
    const sibling = `db.getSiblingDB(${database})`;
    return /^db\s*\./.test(command)
      ? command.replace(/^db/, () => sibling)
      : `${sibling}.getCollection(${targetCollection}).${command}`;
  }
  return `(() => {\n  const pipeline = EJSON.parse(${ejson});\n  return db.getSiblingDB(${database}).getCollection(${targetCollection})\n    .aggregate([...pipeline, { $limit: 20 }]);\n})()`;
}
