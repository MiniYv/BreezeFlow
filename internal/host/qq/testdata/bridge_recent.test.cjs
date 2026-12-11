'use strict';
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync(process.argv[2], 'utf8');

// Extract the recentMsgs adapter. Anchor on the unique property name, then cut
// from its `function (` to the comment that opens the next adapter.
const prop = source.indexOf('recentMsgs: function');
assert.ok(prop >= 0, 'recentMsgs adapter must exist');
const fnStart = source.indexOf('function (chatType, peerUid, count)', prop);
const fnEnd = source.indexOf('\n    // downloadMedia', fnStart);
assert.ok(fnStart >= 0 && fnEnd > fnStart, 'recentMsgs function body not found');
const fnSource = source.slice(fnStart, fnEnd).trim().replace(/,$/, '');

function run(native, count) {
  const calls = [];
  const m = {};
  for (const name of Object.keys(native)) {
    m[name] = (...args) => { calls.push([name, args]); return native[name](...args); };
  }
  const ctx = {
    msgs: () => m,
    peer: (chatType, peerUid) => ({ chatType, peerUid }),
  };
  const recentMsgs = vm.runInNewContext('(' + fnSource + ')', ctx);
  const result = recentMsgs(1, 'u_peer', count);
  return { calls, result };
}

const full = {
  getLatestDbMsgs: () => 'db',
  getAioFirstViewLatestMsgs: () => 'aio',
  getMsgsIncludeSelf: () => 'self',
};

// Full surface: the database read must win over the stale first-view snapshot.
{
  const { calls, result } = run(full, 20);
  assert.equal(result, 'db');
  assert.equal(calls.length, 1);
  assert.equal(calls[0][0], 'getLatestDbMsgs');
  assert.deepEqual(calls[0][1], [{ chatType: 1, peerUid: 'u_peer' }, 20]);
}

// A zero count coerces to the default poll size, still via the db read.
{
  const { calls } = run(full, 0);
  assert.equal(calls[0][0], 'getLatestDbMsgs');
  assert.deepEqual(calls[0][1], [{ chatType: 1, peerUid: 'u_peer' }, 5]);
}

// Older builds without getLatestDbMsgs fall back to the first-view read.
{
  const { calls } = run({ getAioFirstViewLatestMsgs: () => 'aio', getMsgsIncludeSelf: () => 'self' }, 20);
  assert.equal(calls[0][0], 'getAioFirstViewLatestMsgs');
}

// Last resort: getMsgsIncludeSelf with an empty msg id.
{
  const { calls } = run({ getMsgsIncludeSelf: () => 'self' }, 20);
  assert.equal(calls[0][0], 'getMsgsIncludeSelf');
  assert.deepEqual(calls[0][1], [{ chatType: 1, peerUid: 'u_peer' }, '', 20, false]);
}

console.log('recentMsgs adapter tests passed');
