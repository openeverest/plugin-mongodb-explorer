import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import {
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
});
