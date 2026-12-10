import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  mongoshSnippet,
  resultColumns,
  serializeResultsCsv,
  serializeResultsJsonLines,
} from '../src/components/query-panel/query-panel.utils';

describe('query result exports', () => {
  const documents = [
    { name: 'Ada, Lovelace', tags: ['math', 'code'], active: true },
    { name: 'Grace', note: 'said "hello"', active: false },
  ];

  it('serializes JSON Lines without wrapping the page in an array', () => {
    assert.equal(serializeResultsJsonLines(documents).split('\n').length, 2);
    assert.equal(JSON.parse(serializeResultsJsonLines(documents).split('\n')[0]).name, 'Ada, Lovelace');
  });

  it('escapes CSV values and nested objects', () => {
    const csv = serializeResultsCsv(documents, ['name', 'tags']);
    assert.match(csv, /^"name","tags"/);
    assert.match(csv, /"Ada, Lovelace"/);
    assert.match(csv, /"\[""math"",""code""\]"/);
  });

  it('neutralizes spreadsheet formulas in CSV output', () => {
    assert.match(serializeResultsCsv([{ value: '=HYPERLINK("bad")' }], ['value']), /"'=HYPERLINK/);
  });

  it('derives stable visible columns from the returned documents', () => {
    assert.deepEqual(resultColumns(documents), ['name', 'tags', 'active', 'note']);
  });
});

describe('mongosh snippet generation', () => {
  it('preserves Extended JSON through EJSON.parse', () => {
    const snippet = mongoshSnippet(
      'workbench',
      'events',
      'find',
      '{"filter":{"_id":{"$oid":"507f1f77bcf86cd799439011"}},"limit":5}'
    );
    assert.match(snippet, /EJSON\.parse/);
    assert.match(snippet, /getSiblingDB\("workbench"\)/);
    assert.match(snippet, /\.limit\(query\.limit \?\? 20\)/);
  });

  it('adds a safety limit to aggregation commands', () => {
    const snippet = mongoshSnippet('workbench', 'events', 'aggregate', '[{"$match":{}}]');
    assert.match(snippet, /aggregate\(\[\.\.\.pipeline, \{ \$limit: 20 \}\]\)/);
  });

  it('copies MQL commands directly', () => {
    const command = 'db.events.find({ status: "active" }).limit(5)';
    assert.equal(mongoshSnippet('workbench', 'events', 'mql', command), command);
  });
});
