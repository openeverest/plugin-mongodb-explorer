import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
  browseQueryFields,
  buildBrowseQuery,
  formatQuerySource,
  mongoOperatorCompletions,
  validateQuerySource,
} from '../src/components/query-editor/query-editor.utils';

describe('validateQuerySource', () => {
  it('validates find query shape and limits', () => {
    assert.equal(validateQuerySource('find', '{"filter": {}, "limit": 20}'), null);
    assert.match(validateQuerySource('find', '[]') ?? '', /JSON object/);
    assert.match(validateQuerySource('find', '{"delete": true}') ?? '', /do not support/);
    assert.match(validateQuerySource('find', '{"limit": 1.5}') ?? '', /integer/);
  });

  it('validates read-only aggregation pipelines', () => {
    assert.equal(validateQuerySource('aggregate', '[{"$match": {}}]'), null);
    assert.match(validateQuerySource('aggregate', '{}') ?? '', /JSON array/);
    assert.match(validateQuerySource('aggregate', '[{"$out": "archive"}]') ?? '', /disabled/);
    assert.match(validateQuerySource('aggregate', '[{"$match": {}}, {"$limit": 1001}]') ?? '', /integer/);
  });

  it('recognizes pasteable MQL commands without evaluating them', () => {
    assert.equal(
      validateQuerySource(
        'mql',
        'db.events.find({ status: "active" }).sort({ index: 1 }).limit(20)'
      ),
      null
    );
    assert.match(validateQuerySource('mql', 'process.exit(0)') ?? '', /Start with/);
  });
});

describe('query editor helpers', () => {
  it('formats valid Extended JSON', () => {
    assert.equal(
      formatQuerySource('{"filter":{"_id":{"$oid":"507f1f77bcf86cd799439011"}}}'),
      '{\n  "filter": {\n    "_id": {\n      "$oid": "507f1f77bcf86cd799439011"\n    }\n  }\n}'
    );
  });

  it('provides mode-aware MongoDB operator completions', () => {
    assert.ok(mongoOperatorCompletions('find', '$g').includes('$gte'));
    assert.ok(!mongoOperatorCompletions('find', '$g').includes('$group'));
    assert.ok(mongoOperatorCompletions('aggregate', '$gr').includes('$group'));
    assert.ok(mongoOperatorCompletions('find', '$d').includes('$date'));
  });

  it('builds and restores the internal Browse query without exposing it in the editor', () => {
    const source = buildBrowseQuery({
      filter: '{"status":"active"}',
      projection: '{"name":1}',
      sort: '{"index":1}',
      limit: '15',
    });
    const fields = browseQueryFields(source);
    assert.equal(fields.filter, '{\n  "status": "active"\n}');
    assert.equal(fields.projection, '{\n  "name": 1\n}');
    assert.equal(fields.limit, '15');
  });
});
