import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { isHealthy } from '../src/components/cluster-overview/cluster-overview.utils';

describe('cluster health', () => {
  const member = (stateStr: string, health = 1) => ({ name: stateStr, stateStr, health });
  const health = (...members: ReturnType<typeof member>[]) =>
    isHealthy({ sharded: false, replicaSet: { set: 'rs0', members } });

  it('needs a primary and no member down', () => {
    assert.equal(health(member('PRIMARY'), member('SECONDARY')), true);
    assert.equal(health(member('SECONDARY'), member('SECONDARY')), false);
    assert.equal(health(member('PRIMARY'), member('(not reachable/healthy)', 0)), false);
  });

  it('is unknown without replica set data', () => {
    assert.equal(isHealthy({ sharded: false }), undefined);
    assert.equal(isHealthy({ sharded: true, topology: { shards: [], routers: [] } }), undefined);
  });
});
